package spk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/ephemeris/core"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/horizonsfault"
	"github.com/TuSKan/astrogo/internal/horizonsquery"
	"github.com/TuSKan/astrogo/logging"
	"github.com/TuSKan/astrogo/remote"
)

// DOC: https://ssd-api.jpl.nasa.gov/doc/horizons.html
// SELECT: https://ssd.jpl.nasa.gov/horizons/manual.html#select

// HorizonsResult is a single result from the Horizons API.
type HorizonsResult struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Designation string   `json:"designation"`
	Aliases     []string `json:"aliases"`
}

// HorizonsResponse is the response from the Horizons API.
type HorizonsResponse struct {
	Result    string `json:"result"`
	Signature struct {
		Source  string `json:"source"`
		Version string `json:"version"`
	} `json:"signature"`
	Spk       string `json:"spk"`
	SpkFileID string `json:"spk_file_id"`

	// Error is Horizons' own explanation when it declines a request.
	//
	// It was not parsed at all, so a refusal arrived as an empty kernel
	// list and a nil error, and the caller was left to guess. Horizons is
	// specific when it declines — for 101955 Bennu it answers "SPK creation
	// is not available for pre-computed objects in the major body index" —
	// and that sentence is worth more than anything this package can infer.
	Error string `json:"error"`
}

// numbered returns the number of the asteroid kernel names by its number alone,
// "433" or, as Horizons writes it, "433;", and the SPK-ID its kernel is of,
// 20000433.
//
// [core.SmallBodyID] says which numbers there can be, and not the highest one
// Horizons has an asteroid for, 895910 when this was written: that one grows.
// Every SPK-ID SBDB gives, 20000433 or a comet's 1000036, is beyond both.
func numbered(kernel string) (n int, id core.ID, ok bool) {
	n, err := strconv.Atoi(strings.TrimSuffix(kernel, ";"))
	if err != nil {
		return 0, 0, false
	}

	id, ok = core.SmallBodyID(n)

	return n, id, ok
}

// commandCandidates returns the ordered Horizons COMMAND strings generate
// should try for kernel, stopping at the first one that produces a direct SPK.
//
// Horizons reads a number in four ways, all confirmed live:
//
//   - "433;" is the numbered asteroid, 433 Eros, whatever the number.
//   - "433" is looked up among the planets, moons and spacecraft first. It is
//     Eros only because none of them is 433: "1" is Mercury's barycenter, and
//     is refused.
//   - "DES=433;" is a designation and another body altogether, 248370.
//   - An SPK-ID, "20000433", is out of bounds as it stands, and is a
//     designation: "DES=20000433;" is Eros.
//
// So a number has one form that is right, and nothing else is tried for it: the
// answer to "DES=433;" would be stored as 433's. Out of the range of numbered
// asteroids it is an SPK-ID, as every one of SBDB's is, and the bare form would
// be a round trip that cannot succeed.
//
// Anything else, a name or a provisional designation, is tried as it stands and
// then as a designation. A comet's needs Horizons' "closest apparition" suffix
// besides, without which the answer is a table of its apparitions.
func commandCandidates(kernel string) []string {
	if n, _, ok := numbered(kernel); ok {
		return []string{strconv.Itoa(n) + ";"}
	}

	des := "DES=" + kernel + ";"
	desCAP := des + "CAP"

	if _, err := strconv.Atoi(kernel); err == nil {
		return []string{des, desCAP}
	}

	return []string{kernel, des, desCAP}
}

// CacheAPI returns readers for a kernel of the small body kernel names that
// covers startTime to endTime, generating one through JPL Horizons and storing
// it under prefix in fsys when none there does. It is generated for the whole
// days around the interval and one before them, whose dates are in its name, so
// one body may have several. The day before holds where the body was when the
// light seen at startTime left it, if that was within 173 AU. Horizons makes no
// kernel that begins before 1599 December 11, so noon of December 12, TDB, is the
// earliest startTime there can be.
//
// When Horizons gives none, for want of a network or of leave to download, the
// cached kernel that covers most of the interval is returned instead, with a
// warning logged. With a zero startTime or endTime any cached kernel of the
// body serves, and [ErrNoInterval] says there is none.
//
// A plain number names the asteroid of that number.
//
// Horizons delivers a small-body kernel base64-encoded inside its JSON
// response, so this is a real download, asked of the download policy and
// logged exactly like any other.
//
// Storage is a fsys and key prefix, never a directory path: a generated
// kernel lands wherever remote's cache lives, which need not be local
// disk.
func CacheAPI(ctx context.Context, fsys remote.FS, prefix, kernel string, startTime, endTime epoch.Time) ([]*Reader, error) {
	cached, part := openCached(ctx, fsys, prefix, kernel, startTime, endTime)
	if cached != nil {
		return []*Reader{cached}, nil
	}

	if startTime.IsZero() || endTime.IsZero() {
		return nil, fmt.Errorf("%w: kernel %q", ErrNoInterval, kernel)
	}

	readers, err := generate(ctx, fsys, prefix, kernel, startTime, endTime)
	if err == nil || part == "" {
		return readers, err
	}

	reader, openErr := openKernel(ctx, fsys, part)
	if openErr != nil {
		return nil, errors.Join(err, openErr)
	}

	logging.WarnContext(ctx, "using a cached kernel that does not cover the interval and the light time before it",
		"cache_key", part, "start", startTime, "end", endTime, "err", err)

	return []*Reader{reader}, nil
}

// generate has Horizons make kernel for the days around startTime to endTime
// and stores it.
func generate(ctx context.Context, fsys remote.FS, prefix, kernel string, startTime, endTime epoch.Time) ([]*Reader, error) {
	var readers []*Reader

	days := wholeDays(startTime, endTime)
	spkFile := generatedKey(prefix, kernel, days)

	// Generating and storing a small-body SPK kernel via Horizons is a file
	// download in effect (KB–MB delivered base64-encoded inside the JSON
	// response), so it asks the download policy and is logged like any other.
	if err := remote.CheckDownload(remote.JPLHorizonsSPK, spkFile, remote.SizeVaries); err != nil {
		return nil, fmt.Errorf("jpl: SPK kernel %s: %w", kernel, err)
	}

	logging.WarnContext(ctx, "downloading", "endpoint", remote.JPLHorizonsSPK, "cache_key", spkFile)

	var (
		resp    *HorizonsResponse
		refusal string
	)

	for _, command := range commandCandidates(kernel) {
		r, err := apiHorizonsRequest(ctx, command, days)
		if err != nil {
			return nil, fmt.Errorf("jpl: failed to get SPK %s: %w", kernel, err)
		}

		resp = r
		if resp.SpkFileID != "" && resp.Spk != "" {
			break
		}

		if r.Error != "" {
			refusal = r.Error
		}

		// A fault of its own says nothing about the command, so another one is
		// not the answer to it.
		if horizonsfault.ServerFault(collapseWhitespace(r.Error)) {
			break
		}
	}

	// Horizons answered, and declined. Say why it declined rather than
	// returning an empty list with a nil error, which reads as success and
	// surfaces much later as a body that is simply missing.
	if refusal != "" && (resp == nil || resp.Spk == "") {
		explanation := collapseWhitespace(refusal)

		// A fault on Horizons' own server is also a refusal — it wraps both
		// sentinels — but a caller that can tell them apart can retry one and
		// not the other. See ErrHorizonsInternalFault.
		if horizonsfault.ServerFault(explanation) {
			return nil, fmt.Errorf("%w: %w: %s (kernel %q)",
				ErrHorizonsRefused, ErrHorizonsInternalFault, explanation, kernel)
		}

		return nil, fmt.Errorf("%w: %s (kernel %q)", ErrHorizonsRefused, explanation, kernel)
	}

	if resp.SpkFileID != "" && resp.Spk != "" {
		// It is stored under the name it was asked for by, so an answer about
		// another body would be this one's from then on.
		if _, id, ok := numbered(kernel); ok && resp.SpkFileID != strconv.Itoa(int(id)) {
			return nil, fmt.Errorf("%w: %s (kernel %q)", ErrWrongSmallBody, resp.SpkFileID, kernel)
		}

		// Decode base64 SPK
		spkData, err := base64.StdEncoding.DecodeString(strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
				return -1
			}

			return r
		}, resp.Spk))
		if err != nil {
			return nil, fmt.Errorf("jpl: failed to decode SPK data: %w", err)
		}

		if err := remote.WriteFile(ctx, fsys, spkFile, bytes.NewReader(spkData)); err != nil {
			return nil, fmt.Errorf("jpl: failed to save SPK %s: %w", spkFile, err)
		}

		reader, err := openKernel(ctx, fsys, spkFile)
		if err != nil {
			return nil, err
		}

		// A freshly Horizons-generated kernel is validated before being
		// trusted/cached: live-confirmed this session that Horizons can
		// return a DAF file record whose FWARD claims a first summary
		// record exists (FWD != 0) while that record — and everything
		// after the comment area — is entirely zeroed, so ReadSummaries
		// finds nothing despite the file record's own claim. That specific
		// contradiction (FWD != 0 but zero summaries actually read) is
		// what's checked here, not "zero summaries" alone — a kernel that
		// honestly declares FWD == 0 (no summary records at all) is a
		// self-consistent, legitimately empty file, not corrupt (this is
		// exactly the minimal fixture reader_test.go/api_test.go's own
		// synthetic DAF headers use, and must keep working unchanged).
		// Caching the inconsistent case would silently and permanently
		// break every future lookup for kernel, since CacheAPI's own
		// existence check would keep reusing it — delete it and surface a
		// clear error instead.
		if reader.FileRec.FWD != 0 {
			summaries, err := reader.ReadSummaries()
			if err != nil {
				_ = reader.Close()
				_ = remote.RemoveFile(ctx, fsys, spkFile)

				return nil, fmt.Errorf("jpl: validate SPK %s: %w", spkFile, err)
			}

			if len(summaries) == 0 {
				_ = reader.Close()
				_ = remote.RemoveFile(ctx, fsys, spkFile)

				return nil, fmt.Errorf("%w: %s (kernel %s)", ErrHorizonsEmptyKernel, spkFile, kernel)
			}
		}

		readers = append(readers, reader)
	} else {
		hRes, err := parseHorizonsResult(resp.Result)
		if err != nil {
			return nil, fmt.Errorf("jpl: failed to parse Horizons result: %w", err)
		}

		for _, r := range hRes {
			sub, err := CacheAPI(ctx, fsys, prefix, r.ID, startTime, endTime)
			if err != nil {
				err = fmt.Errorf("jpl: failed to get SPK %s: %w", kernel, err)

				// The caller gets none of them to close.
				for _, opened := range readers {
					err = errors.Join(err, opened.Close())
				}

				return nil, err
			}

			readers = append(readers, sub...)
		}
	}

	return readers, nil
}

func apiHorizonsRequest(ctx context.Context, command string, days daySpan) (*HorizonsResponse, error) {
	params := url.Values{}
	params.Set("format", "json")
	params.Set("COMMAND", horizonsquery.Quote(command))
	params.Set("MAKE_EPHEM", "YES")
	params.Set("EPHEM_TYPE", "SPK")
	params.Set("OBJ_DATA", "NO")
	params.Set("START_TIME", fmt.Sprintf("'JD%d'", days.from))
	params.Set("STOP_TIME", fmt.Sprintf("'JD%d'", days.to))

	client := remote.Default()

	var resp HorizonsResponse
	if err := client.GetJSON(ctx, remote.JPLHorizonsSPK, "", params, &resp); err != nil {
		return nil, mapHorizonsStatus(err)
	}

	return &resp, nil
}

// mapHorizonsStatus translates remote's typed HTTP errors into this
// package's documented Horizons sentinels. Non-HTTP errors (registry gate,
// network failures) pass through wrapped.
func mapHorizonsStatus(err error) error {
	var httpErr *remote.HTTPError
	if !errors.As(err, &httpErr) {
		return fmt.Errorf("jpl: horizons request: %w", err)
	}

	// Each sentinel wraps the whole error, not the HTTP error found in it:
	// remote puts [remote.ErrRetriable] and the host around that one.
	//
	// Returning the sentinel alone discarded the status, which broke a rule
	// this repository states elsewhere: a network-tagged test skips on
	// external downtime rather than failing CI, and
	// internal/testutil.SkipOnUpstreamFailure decides that by looking for an
	// error carrying HTTPStatus() int. *remote.HTTPError has one; a bare
	// sentinel does not, so a Horizons 503 — downtime by definition — failed
	// tests that were written to tolerate exactly that (#244).
	//
	// testutil matches through the interface rather than importing this
	// package, so wrapping is all that is needed here and nothing has to
	// learn about Horizons in particular.
	switch httpErr.StatusCode {
	case http.StatusBadRequest:
		return fmt.Errorf("%w: %w", ErrHorizonsBadRequest, err)
	case http.StatusMethodNotAllowed:
		return fmt.Errorf("%w: %w", ErrHorizonsMethodNA, err)
	case http.StatusInternalServerError:
		return fmt.Errorf("%w: %w", ErrHorizonsServerError, err)
	case http.StatusServiceUnavailable:
		return fmt.Errorf("%w: %w", ErrHorizonsUnavailable, err)
	default:
		return fmt.Errorf("%w: %w", ErrHorizonsUnexpected, err)
	}
}

// ParseHorizonsSummary parses the tabular search results returned by Horizons when multiple bodies match a query.
func parseHorizonsResult(data string) ([]HorizonsResult, error) {
	result := []HorizonsResult{}
	scanner := bufio.NewScanner(strings.NewReader(data))

	inTable := false

	for scanner.Scan() {
		line := scanner.Text()

		// Look for the separator line which marks the start of the table
		if strings.Contains(line, "-------") && strings.Contains(line, "------------------") {
			inTable = true
			continue
		}

		if !inTable {
			continue
		}

		// End of table check (usually an empty line or end of matches)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if len(result) > 0 {
				break // End of results
			}

			continue // Skip leading empty lines in table area
		}

		// Horizontal parsing based on expected widths:
		// ID# (0-7), Name (9-43), Designation (44-55), Alias (57+)
		if len(line) < 10 {
			continue
		}

		id := strings.TrimSpace(safeSubstr(line, 0, 10))
		name := strings.TrimSpace(safeSubstr(line, 10, 35))
		desig := strings.TrimSpace(safeSubstr(line, 45, 12))
		alias := strings.TrimSpace(safeSubstr(line, 57, -1))

		if id == "" {
			continue
		}

		result = append(result, HorizonsResult{
			ID:          id,
			Name:        name,
			Designation: desig,
			Aliases:     strings.Split(alias, "/"),
		})
	}

	err := scanner.Err()
	if err != nil {
		return nil, fmt.Errorf("horizons: scan response: %w", err)
	}

	return result, nil
}

func safeSubstr(s string, start, length int) string {
	if start >= len(s) {
		return ""
	}

	if length == -1 || start+length > len(s) {
		return s[start:]
	}

	return s[start : start+length]
}

// openKernel builds a Reader over bucket/key with random access served by
// remote/file's chunk-caching reader — the same path for a local cache, an
// S3 fsys, or anything else a driver serves.
func openKernel(ctx context.Context, fsys remote.FS, key string) (*Reader, error) {
	ra, err := remote.Open(ctx, fsys, key)
	if err != nil {
		return nil, fmt.Errorf("jpl: open SPK %s: %w", key, err)
	}

	reader, err := NewReader(ra)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("jpl: failed to create reader for %s: %w", key, err), ra.Close())
	}

	return reader, nil
}

// collapseWhitespace folds Horizons' multi-line refusal onto one line.
//
// The service formats these for a terminal, with embedded newlines and runs
// of spaces; an error string carrying those wraps badly in a log and reads as
// several failures rather than one.
func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
