package file

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/TuSKan/astrogo/internal/printable"
)

// httpFile is one object, read by range requests.
//
// # Read and ReadAt do different things on purpose
//
// ReadAt is required by [io.ReaderAt] to be safe for concurrent use and to leave
// no cursor behind, so each call is its own ranged GET. That is what makes
// remote's chunked reader — sixteen 64 KiB chunks, 1 MiB resident for any
// object — able to serve a three-gigabyte kernel from a few requests.
//
// Read is sequential and keeps one response body open across calls, because
// issuing a request per Read would be a request per buffer-full. Seek discards
// that body; the next Read opens a new one at the new offset. A caller that
// only ever reads forward therefore makes exactly one request.
//
// # What an answer is trusted with
//
// Nothing makes a server answer a range with that range, and a file read by
// several requests can change between two of them. [httpFile.from] is the one
// place that turns an answer into the bytes asked for, and [httpBody] the one
// that says where they end, so Read, ReadAt and a resumed download agree.
type httpFile struct {
	fsys *httpFS
	url  string
	name string

	// size is the file's as Open found it, or -1. A caller of ReadAt goes by it:
	// remote's chunked reader asks for nothing beyond it.
	size    int64
	version httpVersion

	mu     sync.Mutex
	offset int64
	// body is the file from offset on, or nil.
	body io.ReadCloser
}

// errChanged is an open file whose answers are not all of the same file. Its
// bytes cannot be put together, neither with each other nor with a partial
// download's.
var errChanged = errors.New("the file changed while it was read")

// errTooShort is a server's answer with the whole file, of which the server said
// neither the length nor that it was cut off, and which is shorter than the file
// on record. It is another file, or a part of this one that does not say so.
var errTooShort = errors.New("the server's whole file ends there")

// errSizeUnknown is a seek from the end of a file that has none on record.
var errSizeUnknown = errors.New("the server did not say how long the file is")

// httpVersion is what the answers about one open file have said of it so far.
// It has a lock of its own because ReadAt runs beside a Read that holds
// httpFile's.
//
// The first answer that gives bytes of the file settles which version of it is
// read. What Open found is only a forecast of that one: a file can be replaced
// between the two requests, and a server can describe it otherwise to a HEAD
// than to a GET. Its size alone is held to, when that answer gives none: a body
// that ends before it may have been cut off.
type httpVersion struct {
	mu sync.Mutex

	// header and size describe the file to Stat. The size is -1 until an answer
	// gives it.
	header http.Header
	size   int64

	// read is whether an answer has given bytes, and etag and modified are the
	// first ETag and Last-Modified of those that have.
	read           bool
	etag, modified string
}

// length returns the file's size, or -1 while no answer has given it.
func (v *httpVersion) length() int64 {
	v.mu.Lock()
	defer v.mu.Unlock()

	return v.size
}

// stat returns the headers and the size that describe the file.
func (v *httpVersion) stat() (http.Header, int64) {
	v.mu.Lock()
	defer v.mu.Unlock()

	return v.header, v.size
}

// agree takes in one more answer that gives bytes of the file, with header and
// the file's size, or -1, and returns the size the file has. An answer of
// another version than the earlier ones is [errChanged]. whole is whether all
// of the file was asked for: only then is a first answer free to give another
// size than Open found, since nothing was cut to that one yet.
//
// An answer that leaves out the ETag or the Last-Modified an earlier one gave is
// taken for one of another version as well: a server gives them with every part
// of the file, or with none. Two answers with the same strong ETag are of the
// same bytes whatever their Last-Modified, since a file served by several
// machines has one of each.
func (v *httpVersion) agree(header http.Header, size int64, whole bool) (int64, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	etag, modified := header.Get("ETag"), header.Get("Last-Modified")

	switch same := etag == v.etag && strongETag(etag); {
	case v.etag != "" && etag != v.etag:
		return 0, fmt.Errorf("%w: its ETag was %s and is now %s", errChanged, v.etag, cmp.Or(etag, "missing"))
	case !same && v.modified != "" && modified != v.modified:
		return 0, fmt.Errorf("%w: it was last modified %s and is now %s", errChanged, v.modified, cmp.Or(modified, "undated"))
	case v.size >= 0 && size >= 0 && size != v.size && (v.read || !whole):
		return 0, fmt.Errorf("%w: it was %d bytes long and is now %d", errChanged, v.size, size)
	}

	v.etag, v.modified = cmp.Or(v.etag, etag), cmp.Or(v.modified, modified)

	if size >= 0 {
		v.size = size
	}

	if !v.read {
		v.read = true
		v.describe(header)
	}

	return v.size, nil
}

// describe makes header, of the first answer that gives bytes, what Stat
// reports. What the answer leaves out is as Open found it, and does not count as
// said of these bytes: a strong ETag becomes a weak one, and the Date goes, which
// would vouch for a Last-Modified that is not of its own answer.
func (v *httpVersion) describe(header http.Header) {
	if found := v.header.Get("ETag"); found != "" && header.Get("ETag") == "" {
		if strongETag(found) {
			found = "W/" + found
		}

		header.Set("ETag", found)
	}

	if found := v.header.Get("Last-Modified"); found != "" && header.Get("Last-Modified") == "" {
		header.Set("Last-Modified", found)
		header.Del("Date")
	}

	v.header = header
}

// Stat implements [fs.File]. Once bytes of the file have been read, it
// describes the version they are of.
func (f *httpFile) Stat() (fs.FileInfo, error) {
	header, size := f.version.stat()

	return newHTTPInfo(f.name, size, header), nil
}

// Close implements [fs.File].
func (f *httpFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.closeBody()
}

// Read implements [io.Reader].
//
// After an error the next Read asks the server again, from where this one
// stopped.
func (f *httpFile) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if len(p) == 0 {
		return 0, nil
	}

	if f.body == nil {
		if size := f.version.length(); size >= 0 && f.offset >= size {
			return 0, io.EOF
		}

		// Held open across Read calls, which is this type's whole reason for
		// existing, and closed by closeBody: from Seek, from Close and below.
		body, err := f.from(f.offset, 0)
		if err != nil {
			return 0, err
		}

		f.body = body
	}

	n, err := f.body.Read(p)
	f.offset += int64(n)

	if err != nil && !errors.Is(err, io.EOF) {
		_ = f.closeBody()
	}

	return n, err //nolint:wrapcheck // httpBody's own error, and io.EOF must reach the caller unwrapped
}

// ReadAt implements [io.ReaderAt].
//
// Per that interface's contract this is safe to call concurrently, does not
// move the Read cursor, and returns a non-nil error when it reads fewer than
// len(p) bytes: io.EOF at the end of the file, and an error matching
// [io.ErrUnexpectedEOF] when the transfer was cut off. A server that gives less
// of the range than was asked for is asked for the rest.
//
// A server that does not support ranges sends the whole file every time, of
// which each call reads and throws away the first off bytes.
func (f *httpFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, &fs.PathError{Op: "readat", Path: printable.URL(f.url), Err: fs.ErrInvalid}
	}

	if len(p) == 0 {
		return 0, nil
	}

	if size := f.version.length(); size >= 0 && off >= size {
		return 0, io.EOF
	}

	body, err := f.from(off, off+int64(len(p)))
	if err != nil {
		return 0, err
	}

	defer func() { _ = body.Close() }()

	// A Read from the start can have found the file longer or shorter than Open
	// did, and the caller has cut what it asks for to what Open found.
	if size := f.version.length(); f.size >= 0 && size != f.size {
		return 0, fmt.Errorf("remote/file: read %s: %w: it was %d bytes long and is now %d",
			printable.URL(f.url), errChanged, f.size, size)
	}

	var n int

	for n < len(p) && err == nil {
		var m int

		m, err = body.Read(p[n:])
		n += m
	}

	return n, err
}

// Seek implements [io.Seeker].
//
// Seeking is free: it moves a number and drops any open body. The cost lands on
// the next Read, which opens a new range.
func (f *httpFile) Seek(offset int64, whence int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var abs int64

	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = f.offset + offset
	case io.SeekEnd:
		size := f.version.length()
		if size < 0 {
			return 0, &fs.PathError{Op: "seek", Path: printable.URL(f.url), Err: errSizeUnknown}
		}

		abs = size + offset
	default:
		return 0, &fs.PathError{Op: "seek", Path: printable.URL(f.url), Err: fs.ErrInvalid}
	}

	if abs < 0 {
		return 0, &fs.PathError{Op: "seek", Path: printable.URL(f.url), Err: fs.ErrInvalid}
	}

	if abs != f.offset {
		if err := f.closeBody(); err != nil {
			return 0, err
		}
	}

	f.offset = abs

	return abs, nil
}

// from asks for the file from off on, up to end or to the file's own end when
// end is zero, and returns it as a body whose first byte is the one at off. A
// file that ends before off is io.EOF.
//
// A 206 is trusted only for the bytes its Content-Range names. A 200 is the
// whole file, from a server that does not support ranges, so what comes before
// off is read and thrown away. One whose Content-Range says that it starts later
// is not the whole file.
//
// The Range is sent for the whole file too, since the Content-Range of a 206
// says how long the file is also where its Content-Length is missing.
func (f *httpFile) from(off, end int64) (*httpBody, error) {
	var last string
	if end > 0 {
		last = strconv.FormatInt(end-1, 10)
	}

	rng := "bytes=" + strconv.FormatInt(off, 10) + "-" + last

	resp, err := f.fsys.do(f.fsys.context(), http.MethodGet, f.url, rng)
	if err != nil {
		// Of a file whose size nobody said, a 416 is how its end is found.
		refused, ok := errors.AsType[*statusError](err)
		if ok && refused.code == http.StatusRequestedRangeNotSatisfiable && f.version.length() < 0 {
			return &httpBody{file: f, body: http.NoBody, at: off, stop: off, size: off}, nil
		}

		return nil, err
	}

	body, err := f.accept(resp, off, end)
	if err != nil {
		// Closed without draining it: what is left can be the whole file.
		_ = resp.Body.Close()

		return nil, err
	}

	return body, nil
}

// accept is [httpFile.from]'s reading of resp, the answer to a request for the
// bytes from off to end.
func (f *httpFile) accept(resp *http.Response, off, end int64) (*httpBody, error) {
	partial := resp.StatusCode == http.StatusPartialContent

	// Where the answer starts, where it ends, and how long the file is.
	var start, stop, size int64 = 0, -1, contentLength(resp)

	switch got, named := parseContentRange(resp.Header.Get("Content-Range")); {
	case partial && !named:
		return nil, newStatusError(resp, "it does not say which bytes of the file it holds")
	case partial && got.first != off:
		return nil, newStatusError(resp, fmt.Sprintf("it holds the file from byte %d on, not from byte %d", got.first, off))
	case partial:
		start, stop, size = off, got.last+1, got.size
	case named && got.first != 0:
		return nil, newStatusError(resp, fmt.Sprintf("it holds the file from byte %d on, not all of it", got.first))
	}

	size, err := f.version.agree(resp.Header, size, off == 0 && end == 0)
	if err != nil {
		return nil, fmt.Errorf("remote/file: read %s: %w", printable.URL(f.url), err)
	}

	switch {
	case !partial:
		stop = size
	case size >= 0 && stop > size:
		return nil, fmt.Errorf("remote/file: read %s: %w: it was %d bytes long and has a byte %d now",
			printable.URL(f.url), errChanged, size, stop-1)
	}

	body := &httpBody{file: f, body: resp.Body, at: start, stop: stop, size: size, end: end, whole: !partial}

	if start < off {
		if _, err := io.CopyN(io.Discard, body, off-start); err != nil {
			return nil, err //nolint:wrapcheck // httpBody's own error, and io.EOF says that the file ends before off
		}
	}

	return body, nil
}

func (f *httpFile) closeBody() error {
	if f.body == nil {
		return nil
	}

	err := f.body.Close()
	f.body = nil

	if err != nil {
		return fmt.Errorf("remote/file: close %s: %w", printable.URL(f.url), err)
	}

	return nil
}

// httpBody is a file from some offset on. It ends with io.EOF where the file
// ends, and with an error matching [io.ErrUnexpectedEOF] where the server broke
// off what it had promised.
//
// A server may give less of a range than was asked for, as one does that sends
// a megabyte at a time, and says so in its Content-Range. That is no end:
// the body goes on with the answer to a request for the rest.
type httpBody struct {
	file *httpFile
	body io.ReadCloser
	at   int64 // the offset of the next byte

	stop int64 // where the answer ends, or -1 when it did not say
	size int64 // where the file ends, or -1 when no answer said
	end  int64 // where the range asked for ends, or 0 for the file's end

	whole bool // the answer is all of the file, not a part of it
}

// Read implements [io.Reader].
//
// An end that comes with the last byte of p is left to the next Read, which
// meets it again. A ReadAt has no next one, and the body of its range ends
// before the file on every call: that is no error, and making one is not free.
func (b *httpBody) Read(p []byte) (int, error) {
	for b.stop >= 0 && b.at >= b.stop {
		if b.at == b.size {
			return 0, b.finish()
		}

		if err := b.goOn(); err != nil {
			return 0, err
		}
	}

	if b.stop >= 0 {
		p = p[:min(int64(len(p)), b.stop-b.at)]
	}

	n, err := b.body.Read(p)
	b.at += int64(n)

	switch {
	case err == nil, n == len(p):
		return n, nil
	case b.stop < 0 && errors.Is(err, io.EOF):
		return n, io.EOF
	default:
		return n, b.cutOff(err)
	}
}

// Close implements [io.Closer].
func (b *httpBody) Close() error {
	return b.body.Close() //nolint:wrapcheck // httpFile.closeBody wraps it, and nothing else reports it
}

// goOn replaces an answer that has ended before the file with the answer to a
// request for the rest. Each has at least one byte more, so it comes to an end.
//
// [httpVersion.agree] holds the two to one version, by what they say of it. Of a
// source that says nothing, or the same of two versions, they can be of two. A
// download that goes on from a partial asks for a proof, [ResumeTag], because it
// can do without the partial. This one cannot do without the rest: to ask for a
// proof here would be to have no file at all from a server that sends pieces and
// gives none.
func (b *httpBody) goOn() error {
	_ = b.body.Close()

	next, err := b.file.from(b.at, b.end)
	if errors.Is(err, io.EOF) {
		return b.cutOff(err) // the file would end before a byte it has given
	}

	if err != nil {
		return err
	}

	*b = *next

	return nil
}

// finish is io.EOF, with every byte of the file read, unless the body goes on:
// then it is a longer file than the one whose size is on record.
func (b *httpBody) finish() error {
	if n, _ := io.ReadFull(b.body, make([]byte, 1)); n > 0 {
		return fmt.Errorf("remote/file: read %s: %w: it goes on after byte %d, where it was to end",
			printable.URL(b.file.url), errChanged, b.size)
	}

	return io.EOF
}

// cutOff is err, with which the body ended before the file did. It matches
// io.ErrUnexpectedEOF, unless it was the caller who ended the transfer, which
// says nothing about the server.
func (b *httpBody) cutOff(err error) error {
	at := printable.URL(b.file.url) + " at byte " + strconv.FormatInt(b.at, 10)
	if b.size >= 0 {
		at += " of " + strconv.FormatInt(b.size, 10)
	}

	switch {
	case b.whole && errors.Is(err, io.EOF):
		return fmt.Errorf("remote/file: read %s: %w: %w", at, errTooShort, io.ErrUnexpectedEOF)
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return fmt.Errorf("remote/file: read %s: cut off: %w", at, io.ErrUnexpectedEOF)
	case b.file.fsys.context().Err() != nil:
		return fmt.Errorf("remote/file: read %s: %w", at, whyEnded(b.file.fsys.context(), err))
	default:
		return fmt.Errorf("remote/file: read %s: cut off: %w: %w", at, io.ErrUnexpectedEOF, err)
	}
}

// httpInfo is an object's metadata.
//
// Mode is 0444 and IsDir is false, always: this filesystem serves objects, and
// an HTTP server's directory listing is HTML rather than something io/fs can
// describe. A caller wanting a listing wants remote's endpoint registry, which
// records the files an endpoint serves.
type httpInfo struct {
	name string
	// size is zero for a file whose size the server did not say, as for an
	// empty one: fs.FileInfo has no way to tell them apart.
	size    int64
	modTime time.Time
	// header is that of the response that described the object, exposed through
	// Sys so [ETag] and [ResumeTag] can reach it. fs.FileInfo has no ETag and
	// should not grow one — Sys is the standard library's own escape hatch for
	// exactly this.
	header http.Header
}

func (i httpInfo) Name() string       { return i.name }
func (i httpInfo) Size() int64        { return i.size }
func (i httpInfo) Mode() fs.FileMode  { return 0o444 }
func (i httpInfo) ModTime() time.Time { return i.modTime }
func (i httpInfo) IsDir() bool        { return false }
func (i httpInfo) Sys() any           { return i.header }
