package file

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

// What an httpFile makes of the answers to its range requests, which nothing
// obliges a server to give: another range, the whole file, another version of
// it, or a body that ends early (#1385).

// rangedName is the object the servers here serve, whatever the path.
const rangedName = "de440s.bsp"

// openRanged opens rangedName from a server that answers with h, by a URL whose
// credential no error may show.
func openRanged(ctx context.Context, t *testing.T, h http.HandlerFunc) *httpFile {
	t.Helper()

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	fsys, err := OpenFS(strings.Replace(srv.URL, "://", "://astronomer:hunter2@", 1) + "/pub/")
	if err != nil {
		t.Fatalf("OpenFS: %v", err)
	}

	f, err := WithContext(ctx, fsys).Open(rangedName)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	hf, ok := f.(*httpFile)
	if !ok {
		t.Fatalf("Open over HTTP gave a %T", f)
	}

	t.Cleanup(func() { _ = hf.Close() })

	return hf
}

// stalling serves rangedName over proto, and calls stalled when it is asked with
// method, which it never answers. The body stops at 400 of its 1,000 bytes. What it
// returns is bound to ctx.
func stalling(ctx context.Context, t *testing.T, proto, method string, stalled func()) *httpFS {
	t.Helper()

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Proto != proto {
			t.Errorf("asked over %s, want %s", r.Proto, proto)
		}

		if r.Method == method {
			stalled()
			<-r.Context().Done()

			return
		}

		w.Header().Set("Content-Length", "1000")

		if r.Method == http.MethodGet {
			_, _ = w.Write(make([]byte, 400))
			_ = http.NewResponseController(w).Flush()

			<-r.Context().Done()
		}
	}))
	srv.EnableHTTP2 = proto == "HTTP/2.0"
	srv.StartTLS()
	t.Cleanup(srv.Close)

	fsys, err := OpenFS(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	h, ok := WithContext(ctx, fsys).(*httpFS)
	if !ok {
		t.Fatalf("OpenFS gave a %T", fsys)
	}

	h.client = srv.Client()

	return h
}

// TestAnEndedRequestSaysWhy, over either version of HTTP: whoever ended it for a reason
// of its own did not cancel it.
func TestAnEndedRequestSaysWhy(t *testing.T) {
	t.Parallel()

	why := errors.New("why it was ended") //nolint:err113 // only this test tells it apart

	for _, proto := range []string{"HTTP/1.1", "HTTP/2.0"} {
		for _, stalls := range []string{http.MethodHead, http.MethodGet, "the body"} {
			t.Run(proto+", "+stalls, func(t *testing.T) {
				t.Parallel()

				ctx, end := context.WithCancelCause(t.Context())
				defer end(nil)

				f, err := stalling(ctx, t, proto, stalls, func() { end(why) }).Open(rangedName)
				if err == nil {
					defer func() { _ = f.Close() }()

					if _, err = io.ReadFull(f, make([]byte, 400)); err == nil {
						end(why)

						_, err = f.Read(make([]byte, 1))
					}
				}

				if !errors.Is(err, why) || errors.Is(err, context.Canceled) {
					t.Errorf("it failed with %v, want %v and not context.Canceled", err, why)
				}
			})
		}
	}
}

// TestExistsOfAnEndedCallIsNotNo: what ended it can be that another file is not
// there, as in a group of calls that the first to fail ends.
func TestExistsOfAnEndedCallIsNotNo(t *testing.T) {
	t.Parallel()

	for _, proto := range []string{"HTTP/1.1", "HTTP/2.0"} {
		t.Run(proto, func(t *testing.T) {
			t.Parallel()

			ctx, end := context.WithCancelCause(t.Context())
			defer end(nil)

			fsys := stalling(ctx, t, proto, http.MethodHead, func() {
				end(fmt.Errorf("another file: %w", fs.ErrNotExist))
			})

			if there, err := Exists(ctx, fsys, rangedName); there || err == nil {
				t.Errorf("Exists = %v, %v, want why the call ended", there, err)
			}
		})
	}
}

// asked reads the Range of r, a request for a part of a file of size bytes. The
// last byte is the file's own when r names none.
func asked(t *testing.T, r *http.Request, size int) (first, last int) {
	t.Helper()

	from, to, ok := strings.Cut(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-")

	first, err := strconv.Atoi(from)
	if !ok || err != nil {
		t.Errorf("a GET with the Range %q", r.Header.Get("Range"))
	}

	last, err = strconv.Atoi(to)
	if err != nil || last >= size {
		last = size - 1
	}

	return first, last
}

// answerPart answers with a 206 for the bytes of body from first to last, of
// which it sends the first sent. net/http's server closes the connection of a
// handler that sent less than it said.
func answerPart(w http.ResponseWriter, body []byte, first, last, sent int) {
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, last, len(body)))
	w.Header().Set("Content-Length", strconv.Itoa(last-first+1))
	w.WriteHeader(http.StatusPartialContent)

	_, _ = w.Write(body[first : first+min(sent, last-first+1)])
}

// answerPartOfUnknown answers as answerPart does, but does not say how long body
// is, and a 416 when it has no byte first.
func answerPartOfUnknown(w http.ResponseWriter, body []byte, first, last int) {
	if first >= len(body) {
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)

		return
	}

	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/*", first, last))
	w.WriteHeader(http.StatusPartialContent)

	_, _ = w.Write(body[first : last+1])
}

// answerWhole answers with a 200 and body, of which it sends the first sent.
func answerWhole(w http.ResponseWriter, body []byte, sent int) {
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)

	_, _ = w.Write(body[:min(sent, len(body))])
}

// answerUnsized answers with a 200 and body, and does not say how long it is.
func answerUnsized(w http.ResponseWriter, body []byte) {
	w.WriteHeader(http.StatusOK)

	_ = http.NewResponseController(w).Flush() // so net/http cannot count it either

	_, _ = w.Write(body)
}

// ways are the two ways to read the bytes of f from off on. Both return what
// they got together with the error that ended them, nil for all of them.
var ways = map[string]func(f *httpFile, off, n int) ([]byte, error){
	"Read after Seek": func(f *httpFile, off, _ int) ([]byte, error) {
		if _, err := f.Seek(int64(off), io.SeekStart); err != nil {
			return nil, err
		}

		return io.ReadAll(f)
	},
	"ReadAt": func(f *httpFile, off, n int) ([]byte, error) {
		p := make([]byte, n)
		got, err := f.ReadAt(p, int64(off))

		return p[:got], err
	},
}

// TestHTTPRangeIsTheBytesAskedForOrAnError reads a file of 1000 bytes from byte
// 100 on, from servers that answer a range with something else.
func TestHTTPRangeIsTheBytesAskedForOrAnError(t *testing.T) {
	t.Parallel()

	const off, n = 100, 100

	body := payload(1000)

	for _, tc := range []struct {
		name string
		get  func(w http.ResponseWriter, first, last int)

		second bool  // the file has given bytes before
		is     error // what the error matches, nil for none
		status int   // what its HTTPStatus says, 0 for no such method
	}{
		{
			name: "the range",
			get:  func(w http.ResponseWriter, first, last int) { answerPart(w, body, first, last, 1000) },
		},
		{
			name: "the range, in another case",
			get: func(w http.ResponseWriter, first, last int) {
				w.Header().Set("Content-Range", fmt.Sprintf("Bytes %d-%d/1000", first, last))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(body[first : last+1])
			},
		},
		{
			name: "the range, of a file of unknown size",
			get: func(w http.ResponseWriter, first, last int) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/*", first, last))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(body[first : last+1])
			},
		},
		{
			name: "the whole file",
			get:  func(w http.ResponseWriter, _, _ int) { answerWhole(w, body, 1000) },
		},
		{
			name: "the whole file, of unknown size",
			get:  func(w http.ResponseWriter, _, _ int) { answerUnsized(w, body) },
		},
		{
			name:   "a later range",
			get:    func(w http.ResponseWriter, first, last int) { answerPart(w, body, first+1, last, 1000) },
			is:     ErrHTTPStatus,
			status: http.StatusPartialContent,
		},
		{
			name:   "the first range",
			get:    func(w http.ResponseWriter, first, last int) { answerPart(w, body, 0, last-first, 1000) },
			is:     ErrHTTPStatus,
			status: http.StatusPartialContent,
		},
		{
			name: "a range it does not name",
			get: func(w http.ResponseWriter, first, last int) {
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(body[first : last+1])
			},
			is:     ErrHTTPStatus,
			status: http.StatusPartialContent,
		},
		{
			name: "a range that is none",
			get: func(w http.ResponseWriter, first, last int) {
				w.Header().Set("Content-Range", "bytes */1000")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(body[first : last+1])
			},
			is:     ErrHTTPStatus,
			status: http.StatusPartialContent,
		},
		{
			name:   "nothing",
			get:    func(w http.ResponseWriter, _, _ int) { w.WriteHeader(http.StatusNoContent) },
			is:     ErrHTTPStatus,
			status: http.StatusNoContent,
		},
		{
			name: "the whole file, by its range",
			get: func(w http.ResponseWriter, _, _ int) {
				w.Header().Set("Content-Range", "bytes 0-999/1000")
				answerWhole(w, body, 1000)
			},
		},
		{
			name: "the range, as the whole file",
			get: func(w http.ResponseWriter, first, last int) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/1000", first, last))
				answerUnsized(w, body[first:])
			},
			is:     ErrHTTPStatus,
			status: http.StatusOK,
		},
		{
			name: "a promise",
			get: func(w http.ResponseWriter, _, _ int) {
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write(body)
			},
			is:     ErrHTTPStatus,
			status: http.StatusAccepted,
		},
		{
			name: "the range, cut off",
			get:  func(w http.ResponseWriter, first, last int) { answerPart(w, body, first, last, 10) },
			is:   io.ErrUnexpectedEOF,
		},
		{
			name: "the range, cut off before its first byte",
			get:  func(w http.ResponseWriter, first, last int) { answerPart(w, body, first, last, 0) },
			is:   io.ErrUnexpectedEOF,
		},
		{
			name: "a part of the range",
			get:  func(w http.ResponseWriter, first, last int) { answerPart(w, body, first, min(last, first+29), 1000) },
		},
		{
			name: "a part of the range, and bytes it does not name",
			get: func(w http.ResponseWriter, first, last int) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/1000", first, min(last, first+29)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(body[first:min(last+1, first+30)])

				if first+30 < len(body) { // past the file's end they would be a longer file
					_, _ = w.Write(make([]byte, 5000))
				}
			},
		},
		{
			name:   "a refusal of the range",
			get:    func(w http.ResponseWriter, _, _ int) { w.WriteHeader(http.StatusRequestedRangeNotSatisfiable) },
			is:     ErrHTTPStatus,
			status: http.StatusRequestedRangeNotSatisfiable,
		},
		{
			name: "a part of the range, then a server out of service",
			get: func(w http.ResponseWriter, first, last int) {
				if first != off {
					w.WriteHeader(http.StatusServiceUnavailable)

					return
				}

				answerPart(w, body, first, min(last, first+29), 1000)
			},
			is:     ErrHTTPStatus,
			status: http.StatusServiceUnavailable,
		},
		{
			name: "a part of the range, then a whole file that ends before it",
			get: func(w http.ResponseWriter, first, last int) {
				if first != off {
					answerUnsized(w, body[:first-1])

					return
				}

				answerPart(w, body, first, min(last, first+29), 1000)
			},
			is: io.ErrUnexpectedEOF,
		},
		{
			name: "the whole file, cut off",
			get:  func(w http.ResponseWriter, _, _ int) { answerWhole(w, body, 150) },
			is:   io.ErrUnexpectedEOF,
		},
		{
			name: "the whole file, cut off before the range",
			get:  func(w http.ResponseWriter, _, _ int) { answerWhole(w, body, 50) },
			is:   io.ErrUnexpectedEOF,
		},
		{
			name: "the whole file, ended early and of unknown size",
			get:  func(w http.ResponseWriter, _, _ int) { answerUnsized(w, body[:150]) },
			is:   io.ErrUnexpectedEOF,
		},
		{
			name: "the range, dropped",
			get: func(w http.ResponseWriter, first, last int) {
				answerPart(w, body, first, last, 10)
				_ = http.NewResponseController(w).Flush()

				panic(http.ErrAbortHandler)
			},
			is: io.ErrUnexpectedEOF,
		},
		{
			name: "the range, dropped before the answer",
			get:  func(http.ResponseWriter, int, int) { panic(http.ErrAbortHandler) },
			is:   io.ErrUnexpectedEOF,
		},
		{
			name: "the range, of the version the server serves",
			get: func(w http.ResponseWriter, first, last int) {
				w.Header().Set("ETag", `"v2"`)
				answerPart(w, body, first, last, 1000)
			},
		},
		{
			name: "the range, of another version",
			get: func(w http.ResponseWriter, first, last int) {
				w.Header().Set("ETag", `"v2"`)
				answerPart(w, body, first, last, 1000)
			},
			second: true,
			is:     errChanged,
		},
		{
			name: "the whole file, of another version",
			get: func(w http.ResponseWriter, _, _ int) {
				w.Header().Set("ETag", `W/"v1"`)
				answerWhole(w, body, 1000)
			},
			second: true,
			is:     errChanged,
		},
		{
			name: "the range, from another machine",
			get: func(w http.ResponseWriter, first, last int) {
				w.Header().Set("Last-Modified", "Wed, 21 Oct 2015 07:28:00 GMT")
				answerPart(w, body, first, last, 1000)
			},
			second: true,
		},
		{
			name: "the range, of a newer file",
			get: func(w http.ResponseWriter, first, last int) {
				w.Header().Del("ETag")
				w.Header().Set("Last-Modified", "Wed, 21 Oct 2015 07:28:00 GMT")
				answerPart(w, body, first, last, 1000)
			},
			second: true,
			is:     errChanged,
		},
		{
			name: "the range, that ends past the file",
			get: func(w http.ResponseWriter, first, _ int) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-1000/*", first))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(append(bytes.Clone(body[first:]), 'x'))
			},
			is: errChanged,
		},
		{
			name: "the range, of a longer file",
			get: func(w http.ResponseWriter, first, last int) {
				answerPart(w, append(bytes.Clone(body), 'x'), first, last, 1000)
			},
			is: errChanged,
		},
		{
			name: "the whole file, a shorter one",
			get:  func(w http.ResponseWriter, _, _ int) { answerWhole(w, body[:900], 1000) },
			is:   errChanged,
		},
	} {
		for way, read := range ways {
			t.Run(tc.name+"/"+way, func(t *testing.T) {
				t.Parallel()

				good := tc.second

				f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("ETag", `"v1"`)
					w.Header().Set("Last-Modified", "Wed, 21 Oct 2015 07:27:59 GMT")

					if r.Method == http.MethodHead {
						w.Header().Set("Content-Length", "1000")

						return
					}

					first, last := asked(t, r, len(body))

					if good {
						good = false

						answerPart(w, body, first, last, 1000)

						return
					}

					tc.get(w, first, last)
				})

				if tc.second {
					if n, err := f.ReadAt(make([]byte, 1), 0); n != 1 || err != nil {
						t.Fatalf("the first ReadAt = %d, %v", n, err)
					}
				}

				want := body[off:]
				if way == "ReadAt" {
					want = want[:n]
				}

				got, err := read(f, off, n)

				if !bytes.HasPrefix(want, got) {
					t.Errorf("%d bytes that are not the file's from byte %d on", len(got), off)
				}

				if tc.is == nil {
					if err != nil || len(got) != len(want) {
						t.Errorf("%d bytes and %v, want %d and no error", len(got), err, len(want))
					}

					return
				}

				if !errors.Is(err, tc.is) {
					t.Fatalf("error %v, want %v", err, tc.is)
				}

				for _, other := range []error{io.EOF, io.ErrUnexpectedEOF, errChanged, ErrHTTPStatus} {
					if !errors.Is(tc.is, other) && errors.Is(err, other) {
						t.Errorf("error %v matches %v too", err, other)
					}
				}

				var answer interface{ HTTPStatus() int }
				if ok := errors.As(err, &answer); ok != (tc.status != 0) || ok && answer.HTTPStatus() != tc.status {
					t.Errorf("error %v does not have the status %d", err, tc.status)
				}

				if silent, ok := errors.AsType[*url.Error](err); ok != strings.HasSuffix(tc.name, "before the answer") {
					t.Errorf("a request that was answered is reported as one that was not, or the reverse: %v", silent)
				}

				assertNames(t, err, f)
			})
		}
	}
}

// assertNames fails t unless err shows the URL of f, and its credential not.
func assertNames(t *testing.T, err error, f *httpFile) {
	t.Helper()

	if shown := strings.Replace(f.url, "astronomer:hunter2@", "", 1); !strings.Contains(err.Error(), shown) {
		t.Errorf("error %q does not name %s", err, shown)
	}

	if strings.Contains(err.Error(), "astronomer") || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("error %q shows a credential", err)
	}
}

// TestHTTPReadStopsAtTheSizeOnRecord: a body that goes on past the file's end is
// that of another file, which only a read to the end can find out.
func TestHTTPReadStopsAtTheSizeOnRecord(t *testing.T) {
	t.Parallel()

	body := payload(1000)

	f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", "990")

			return
		}

		answerUnsized(w, body)
	})

	got, err := io.ReadAll(f)
	if !bytes.Equal(got, body[:990]) || !errors.Is(err, errChanged) {
		t.Fatalf("ReadAll = %d bytes and %v, want the first 990 and errChanged", len(got), err)
	}

	assertNames(t, err, f)

	p := make([]byte, 20)
	if n, err := f.ReadAt(p, 980); n != 10 || !errors.Is(err, errChanged) || !bytes.Equal(p[:n], body[980:990]) {
		t.Errorf("ReadAt(980) = %d, %v, want the last 10 bytes and errChanged", n, err)
	}
}

// TestHTTPFirstAnswerSettlesTheVersion: what Open found is a forecast. A file
// read from its start is the one that is served, however it was described, and
// Stat speaks of that one afterwards.
func TestHTTPFirstAnswerSettlesTheVersion(t *testing.T) {
	t.Parallel()

	const older, newer = "Wed, 21 Oct 2015 07:27:59 GMT", "Wed, 21 Oct 2015 07:28:00 GMT"

	body := payload(1000)

	open := func(t *testing.T, header http.Header) *httpFile {
		t.Helper()

		return openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.Header().Set("ETag", `"v1"`)
				w.Header().Set("Last-Modified", older)
				w.Header().Set("Content-Length", "990")

				return
			}

			for name := range header {
				w.Header().Set(name, header.Get(name))
			}

			first, last := asked(t, r, len(body))
			answerPart(w, body, first, last, 1000)
		})
	}

	for _, tc := range []struct {
		name     string
		header   http.Header
		etag     string
		modified string
	}{
		{"of another ETag", http.Header{"Etag": {`"v2"`}, "Last-Modified": {newer}}, "v2", newer},
		{"of no ETag", http.Header{"Last-Modified": {newer}}, `W/"v1`, newer},
		{"of no time", http.Header{"Etag": {`"v2"`}}, "v2", older},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := open(t, tc.header)

			if got, err := io.ReadAll(f); err != nil || !bytes.Equal(got, body) {
				t.Fatalf("ReadAll = %d bytes, %v, want all that is served", len(got), err)
			}

			info, err := f.Stat()
			if err != nil {
				t.Fatalf("Stat: %v", err)
			}

			if info.Name() != rangedName || info.Size() != 1000 || ETag(info) != tc.etag ||
				info.ModTime().Format(http.TimeFormat) != tc.modified {
				t.Errorf("Stat after the read = %s, %d bytes, ETag %s, %s, want the version read",
					info.Name(), info.Size(), ETag(info), info.ModTime())
			}

			// A caller of ReadAt may have cut what it asks for to 990 bytes.
			if n, err := f.ReadAt(make([]byte, 10), 0); n != 0 || !errors.Is(err, errChanged) {
				t.Errorf("ReadAt of a file longer than Open said = %d, %v, want 0 and errChanged", n, err)
			} else {
				assertNames(t, err, f)
			}
		})
	}

	t.Run("not read from its start", func(t *testing.T) {
		t.Parallel()

		for way, read := range ways {
			if got, err := read(open(t, nil), 100, 100); len(got) != 0 || !errors.Is(err, errChanged) {
				t.Errorf("%s = %d bytes, %v, want errChanged for a file of another size", way, len(got), err)
			}
		}
	})
}

// TestHTTPLaterAnswerIsOfTheFirstVersion: only the first answer is free to
// differ from what Open found, also when it is the whole file that is asked for
// again.
func TestHTTPLaterAnswerIsOfTheFirstVersion(t *testing.T) {
	t.Parallel()

	const older, newer = "Wed, 21 Oct 2015 07:27:59 GMT", "Wed, 21 Oct 2015 07:28:00 GMT"

	for _, tc := range []struct {
		name string
		etag string // that of the first answer
		// Those of the later answers.
		again    string
		modified string
		size     int

		is error
	}{
		{"the same", "", "", older, 1000, nil},
		{"of another size", "", "", older, 1010, errChanged},
		{"of another size, by the same ETag", `"v1"`, `"v1"`, older, 1010, errChanged},
		{"of another ETag", `"v1"`, `"v2"`, older, 1000, errChanged},
		{"of a weak ETag that was strong", `"v1"`, `W/"v1"`, older, 1000, errChanged},
		{"of no ETag any more", `"v1"`, "", older, 1000, errChanged},
		{"of an ETag by now", "", `"v1"`, older, 1000, nil},
		{"newer, by the same strong ETag", `"v1"`, `"v1"`, newer, 1000, nil},
		{"newer, by the same weak ETag", `W/"v1"`, `W/"v1"`, newer, 1000, errChanged},
		{"newer, by no ETag", "", "", newer, 1000, errChanged},
		{"newer, by an ETag by now", "", `"v1"`, newer, 1000, errChanged},
		{"of no time any more, by the same strong ETag", `"v1"`, `"v1"`, "", 1000, nil},
		{"of no time any more, by no ETag", "", "", "", 1000, errChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gets atomic.Int32

			f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
				etag, modified, size := tc.etag, older, 1000
				if r.Method == http.MethodGet && gets.Add(1) > 1 {
					etag, modified, size = tc.again, tc.modified, tc.size
				}

				w.Header().Set("ETag", etag)
				w.Header().Set("Last-Modified", modified)
				answerWhole(w, payload(size), size)
			})

			if got, err := io.ReadAll(f); err != nil || len(got) != 1000 {
				t.Fatalf("the first ReadAll = %d bytes, %v", len(got), err)
			}

			if _, err := f.Seek(0, io.SeekStart); err != nil {
				t.Fatalf("Seek: %v", err)
			}

			got, err := io.ReadAll(f)
			if !errors.Is(err, tc.is) || tc.is == nil && len(got) != 1000 || tc.is != nil && len(got) != 0 {
				t.Errorf("the second ReadAll = %d bytes, %v, want %v", len(got), err, tc.is)
			}
		})
	}
}

// TestHTTPReadAtAsksForNoMoreThanItsRange, also when it comes in parts.
func TestHTTPReadAtAsksForNoMoreThanItsRange(t *testing.T) {
	t.Parallel()

	var (
		body = payload(1000)
		mu   sync.Mutex
		asks []string
	)

	f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", "1000")

			return
		}

		func() {
			mu.Lock()
			defer mu.Unlock()

			asks = append(asks, r.Header.Get("Range"))
		}()

		first, last := asked(t, r, len(body))
		answerPart(w, body, first, min(last, first+39), 1000)
	})

	p := make([]byte, 100)
	if n, err := f.ReadAt(p, 500); n != 100 || err != nil || !bytes.Equal(p, body[500:600]) {
		t.Errorf("ReadAt(500) = %d, %v, want 100 bytes of the file", n, err)
	}

	mu.Lock()
	defer mu.Unlock()

	if want := []string{"bytes=500-599", "bytes=540-599", "bytes=580-599"}; !slices.Equal(asks, want) {
		t.Errorf("the server was asked for %q, want %q", asks, want)
	}
}

// TestHTTPStatVouchesForNoMoreThanTheAnswer: a download asks Stat which version
// its bytes are of. An answer that does not say leaves that open, and what the
// HEAD said does not close it.
func TestHTTPStatVouchesForNoMoreThanTheAnswer(t *testing.T) {
	t.Parallel()

	const modified, date = "Wed, 19 Jun 2013 14:47:30 GMT", "Wed, 01 Jul 2026 00:00:00 GMT"

	body := payload(1000)
	dated := `"` + modified + `", 1000 bytes`

	for _, tc := range []struct {
		name        string
		head, get   http.Header
		found, read string // the ResumeTag of each
		etag        string // the ETag once it is read
	}{
		{"all of it", http.Header{"Etag": {`"v1"`}}, http.Header{"Etag": {`"v1"`}}, `"v1"`, `"v1"`, "v1"},
		{"no ETag", http.Header{"Etag": {`"v1"`}}, nil, `"v1"`, "", `W/"v1`},
		{"no ETag, that was weak", http.Header{"Etag": {`W/"v1"`}}, nil, "", "", `W/"v1`},
		{
			"no ETag, but a time", http.Header{"Etag": {`"v1"`}}, http.Header{"Last-Modified": {modified}},
			`"v1"`, "", `W/"v1`,
		},
		{
			"a time", http.Header{"Last-Modified": {modified}}, http.Header{"Last-Modified": {modified}},
			dated, dated, "W/1000-1371653250000000000",
		},
		{"no time", http.Header{"Last-Modified": {modified}}, nil, dated, "", "W/1000-1371653250000000000"},
		{"an ETag of its own", http.Header{"Last-Modified": {modified}}, http.Header{"Etag": {`"v1"`}}, dated, `"v1"`, "v1"},
	} {
		for _, from := range []int{0, 400} {
			t.Run(fmt.Sprintf("%s, from %d", tc.name, from), func(t *testing.T) {
				t.Parallel()

				f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
					header := tc.get
					if r.Method == http.MethodHead {
						header = tc.head
					}

					w.Header().Set("Date", date)

					for name := range header {
						w.Header().Set(name, header.Get(name))
					}

					if r.Method == http.MethodHead {
						w.Header().Set("Content-Length", "1000")

						return
					}

					first, last := asked(t, r, len(body))
					answerPart(w, body, first, last, 1000)
				})

				stat := func() fs.FileInfo {
					info, err := f.Stat()
					if err != nil {
						t.Fatalf("Stat: %v", err)
					}

					return info
				}

				if got := ResumeTag(stat()); got != tc.found {
					t.Errorf("ResumeTag before the first read = %s, want the HEAD's %s", got, tc.found)
				}

				if got, err := ways["Read after Seek"](f, from, 0); err != nil || !bytes.Equal(got, body[from:]) {
					t.Fatalf("read %d bytes, %v", len(got), err)
				}

				if got := ResumeTag(stat()); got != tc.read {
					t.Errorf("ResumeTag of what was read = %s, want %s", got, tc.read)
				}

				if got := ETag(stat()); got != tc.etag {
					t.Errorf("ETag of what was read = %s, want %s", got, tc.etag)
				}
			})
		}
	}
}

// TestHTTPAsksForTheFileAsItIs: a server free to compress what it sends says
// the size and the ETag of the compressed copy, and may send it to a client
// that did not ask for it.
func TestHTTPAsksForTheFileAsItIs(t *testing.T) {
	t.Parallel()

	var methods []string

	f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)

		if got := r.Header.Values("Accept-Encoding"); !slices.Equal(got, []string{"identity"}) {
			t.Errorf("%s with Accept-Encoding %q, want identity", r.Method, got)
		}

		answerUnsized(w, []byte("abc"))
	})

	if got, err := io.ReadAll(f); string(got) != "abc" || err != nil {
		t.Errorf("ReadAll = %q, %v", got, err)
	}

	if want := []string{http.MethodHead, http.MethodGet, http.MethodGet}; !slices.Equal(methods, want) {
		t.Errorf("asked with %q, want %q", methods, want)
	}
}

// TestHTTPClosesEveryAnswer: an answer that is refused, or read to the end of
// what it names, holds its connection until it is closed.
func TestHTTPClosesEveryAnswer(t *testing.T) {
	t.Parallel()

	body := payload(1000)

	for _, tc := range []struct {
		name string
		get  func(w http.ResponseWriter, first, last int)
	}{
		{"the range", func(w http.ResponseWriter, first, last int) { answerPart(w, body, first, last, 1000) }},
		{"a part of it", func(w http.ResponseWriter, first, last int) {
			answerPart(w, body, first, min(last, first+29), 1000)
		}},
		{"another range", func(w http.ResponseWriter, first, last int) { answerPart(w, body, first+1, last, 1000) }},
		{"another size", func(w http.ResponseWriter, _, _ int) { answerWhole(w, body[:999], 1000) }},
		{"cut off before the range", func(w http.ResponseWriter, _, _ int) { answerWhole(w, body, 50) }},
		{"nothing", func(w http.ResponseWriter, _, _ int) { w.WriteHeader(http.StatusNoContent) }},
		{"a refusal", func(w http.ResponseWriter, _, _ int) { w.WriteHeader(http.StatusForbidden) }},
	} {
		for way, read := range ways {
			t.Run(tc.name+"/"+way, func(t *testing.T) {
				t.Parallel()

				f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodHead {
						w.Header().Set("Content-Length", "1000")

						return
					}

					first, last := asked(t, r, len(body))
					tc.get(w, first, last)
				})

				// Not over http.DefaultTransport: a server that another test closes
				// can take an answer from a request over that.
				counted := &countingTransport{RoundTripper: f.fsys.client.Transport}
				f.fsys.client.Transport = counted

				_, readErr := read(f, 100, 100)

				if err := f.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}

				if opened, closed := counted.opened.Load(), counted.closed.Load(); opened == 0 || opened != closed {
					t.Errorf("%d answers, of which %d were closed; the read ended with %v", opened, closed, readErr)
				}
			})
		}
	}
}

// countingTransport counts the response bodies it hands out and those closed.
type countingTransport struct {
	http.RoundTripper

	opened, closed atomic.Int64
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.RoundTripper.RoundTrip(r)
	if err != nil {
		return nil, err //nolint:wrapcheck // a test double, whose errors are those it wraps
	}

	c.opened.Add(1)

	resp.Body = &countedBody{ReadCloser: resp.Body, closed: &c.closed}

	return resp, nil
}

type countedBody struct {
	io.ReadCloser

	once   sync.Once
	closed *atomic.Int64
}

func (b *countedBody) Close() error {
	b.once.Do(func() { b.closed.Add(1) })

	return b.ReadCloser.Close() //nolint:wrapcheck // a test double, whose errors are those it wraps
}

// TestHTTPBodyThatFailsKeepsTheCause: a connection that is reset is a cut-off
// too, and still says what it was. Only some systems report one as a reset, so
// the body is not a server's.
func TestHTTPBodyThatFailsKeepsTheCause(t *testing.T) {
	t.Parallel()

	b := httpBody{
		file: &httpFile{fsys: &httpFS{}, url: "https://astronomer:hunter2@mirror.example/pub/" + rangedName},
		body: io.NopCloser(io.MultiReader(strings.NewReader("abc"), iotest.ErrReader(errBodyClose))),
		stop: 10,
		size: 10,
	}

	got, err := io.ReadAll(&b)
	if string(got) != "abc" || !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, errBodyClose) {
		t.Fatalf("ReadAll = %q, %v, want abc, io.ErrUnexpectedEOF and the cause", got, err)
	}

	want := "remote/file: read https://mirror.example/pub/de440s.bsp at byte 3 of 10: cut off: unexpected EOF: " +
		errBodyClose.Error()
	if err.Error() != want {
		t.Errorf("error %q, want %q", err, want)
	}
}

// TestHTTPReadGoesOnAfterACutOff: a Read that failed is tried again by the next
// one, from the byte it had come to.
func TestHTTPReadGoesOnAfterACutOff(t *testing.T) {
	t.Parallel()

	body := payload(1000)

	var ranges []string

	f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", "1000")

			return
		}

		ranges = append(ranges, r.Header.Get("Range"))
		first, last := asked(t, r, len(body))
		answerPart(w, body, first, last, 400)
	})

	var got []byte

	for cuts := 0; ; cuts++ {
		part, err := io.ReadAll(f)
		got = append(got, part...)

		if err == nil {
			break
		}

		if !errors.Is(err, io.ErrUnexpectedEOF) || cuts == 3 {
			t.Fatalf("after %d bytes and %d cuts: %v", len(got), cuts, err)
		}
	}

	if !bytes.Equal(got, body) {
		t.Errorf("the parts add up to %d bytes that are not the file", len(got))
	}

	if want := []string{"bytes=0-", "bytes=400-", "bytes=800-"}; !slices.Equal(ranges, want) {
		t.Errorf("asked for %q, want %q", ranges, want)
	}

	// Nor are no bytes asked for, or those before the first.
	for what, read := range map[string]func() (int, error){
		"Read of nothing":   func() (int, error) { return f.Read(nil) },
		"ReadAt of nothing": func() (int, error) { return f.ReadAt(nil, 10) },
		"ReadAt before the start": func() (int, error) {
			n, err := f.ReadAt(make([]byte, 1), -1)
			if errors.Is(err, fs.ErrInvalid) {
				err = nil
			}

			return n, err
		},
	} {
		if n, err := read(); n != 0 || err != nil || len(ranges) != 3 {
			t.Errorf("%s = %d, %v after %d requests, want nothing after 3", what, n, err, len(ranges))
		}
	}

	// The file's end is not asked for again.
	if n, err := f.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) || len(ranges) != 3 {
		t.Errorf("Read at the end = %d, %v after %d requests, want 0, io.EOF after 3", n, err, len(ranges))
	}

	// ReadAt asks for its own bytes and no more.
	if n, err := f.ReadAt(make([]byte, 100), 200); n != 100 || err != nil || ranges[3] != "bytes=200-299" {
		t.Errorf("ReadAt(100 bytes, 200) = %d, %v, by the Range %q", n, err, ranges[3])
	}
}

// TestHTTPReadOfACanceledCallerIsNotACutOff: the caller ended the transfer, so
// the error is the caller's own, and not one that speaks of the server.
func TestHTTPReadOfACanceledCallerIsNotACutOff(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	body := payload(1000)

	f := openRanged(ctx, t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", "1000")

			return
		}

		answerPart(w, body, 0, 999, 400)
		_ = http.NewResponseController(w).Flush()

		<-r.Context().Done()
	})

	if _, err := io.ReadFull(f, make([]byte, 400)); err != nil {
		t.Fatalf("ReadFull: %v", err)
	}

	cancel()

	_, err := f.Read(make([]byte, 1))
	if !errors.Is(err, context.Canceled) || errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("Read of a canceled caller = %v, want context.Canceled and not io.ErrUnexpectedEOF", err)
	}
}

// TestHTTPFileKeepsTheFirstVersionItSaw: the ETag and the size the answers are
// held to are those of the first that gave any, not of the probe alone.
func TestHTTPFileKeepsTheFirstVersionItSaw(t *testing.T) {
	t.Parallel()

	body := payload(1000)

	for name, second := range map[string]http.HandlerFunc{
		"the ETag": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("ETag", `"v2"`)
			answerWhole(w, body, 1000)
		},
		"the size": func(w http.ResponseWriter, _ *http.Request) {
			answerWhole(w, body[:999], 1000)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gets := 0

			f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					gets++
				}

				switch gets {
				case 0, 1: // the probe
					answerUnsized(w, body)
				case 2:
					w.Header().Set("ETag", `"v1"`)
					answerWhole(w, body, 1000)
				default:
					second(w, r)
				}
			})

			p := make([]byte, 100)

			if n, err := f.ReadAt(p, 100); n != 100 || err != nil {
				t.Fatalf("first ReadAt = %d, %v", n, err)
			}

			if n, err := f.ReadAt(p, 100); n != 0 || !errors.Is(err, errChanged) {
				t.Errorf("ReadAt of another version = %d, %v, want 0 and errChanged", n, err)
			}
		})
	}
}

// TestHTTPFileOfUnknownSize: a server that says of no answer how long the file
// is has only the body's end to say it with, and Stat's zero is not a size.
func TestHTTPFileOfUnknownSize(t *testing.T) {
	t.Parallel()

	body := payload(1000)

	for name, get := range map[string]http.HandlerFunc{
		"chunked": func(w http.ResponseWriter, _ *http.Request) { answerUnsized(w, body) },
		"30 bytes at a time": func(w http.ResponseWriter, r *http.Request) {
			first, last := asked(t, r, len(body))
			answerPartOfUnknown(w, body, first, min(last, first+29))
		},
		"ranges of it": func(w http.ResponseWriter, r *http.Request) {
			first, last := asked(t, r, len(body))
			answerPartOfUnknown(w, body, first, last)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var gets atomic.Int64

			f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					answerUnsized(w, nil)

					return
				}

				gets.Add(1)
				get(w, r)
			})

			if info, err := f.Stat(); err != nil || info.Size() != 0 {
				t.Errorf("Stat = %v, %v, want a size of zero", info, err)
			}

			if pos, err := f.Seek(0, io.SeekEnd); !errors.Is(err, errSizeUnknown) {
				t.Errorf("Seek from the end = %d, %v, want errSizeUnknown", pos, err)
			}

			if got, err := io.ReadAll(f); err != nil || !bytes.Equal(got, body) {
				t.Errorf("ReadAll = %d bytes, %v, want the file", len(got), err)
			}

			// The end that was found is not asked for again.
			before := gets.Load()
			if n, err := f.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) || gets.Load() != before {
				t.Errorf("Read at the end = %d, %v after %d requests more, want 0, io.EOF after none", n, err, gets.Load()-before)
			}

			p := make([]byte, 100)
			if n, err := f.ReadAt(p, 500); n != 100 || err != nil || !bytes.Equal(p, body[500:600]) {
				t.Errorf("ReadAt(500) = %d, %v, want 100 bytes of the file", n, err)
			}

			if n, err := f.ReadAt(p, 950); n != 50 || !errors.Is(err, io.EOF) || !bytes.Equal(p[:n], body[950:]) {
				t.Errorf("ReadAt(950) = %d, %v, want the last 50 bytes and io.EOF", n, err)
			}

			// Through Open, whose chunks a file of no known size does without.
			g, err := Open(t.Context(), f.fsys, rangedName)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}

			if n, err := g.ReadAt(p, 500); n != 100 || err != nil || !bytes.Equal(p, body[500:600]) {
				t.Errorf("File.ReadAt(500) = %d, %v, want 100 bytes of the file", n, err)
			}

			if err := g.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			if n, err := g.ReadAt(p, 500); n != 0 || !errors.Is(err, ErrReaderAtClosed) {
				t.Errorf("File.ReadAt after Close = %d, %v, want ErrReaderAtClosed", n, err)
			}
		})
	}

	t.Run("a part of it, ended early", func(t *testing.T) {
		t.Parallel()

		f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				answerUnsized(w, nil)

				return
			}

			first, last := asked(t, r, len(body))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/*", first, last))
			w.WriteHeader(http.StatusPartialContent)
			_ = http.NewResponseController(w).Flush() // and does not count what it sends
			_, _ = w.Write(body[first : first+(last-first+1)/2])
		})

		p := make([]byte, 100)
		if n, err := f.ReadAt(p, 500); n != 50 || !errors.Is(err, io.ErrUnexpectedEOF) || !bytes.Equal(p[:n], body[500:550]) {
			t.Errorf("ReadAt(500) = %d, %v, want 50 bytes of the file and io.ErrUnexpectedEOF", n, err)
		}
	})

	t.Run("a part of it, then a file that ends before the rest", func(t *testing.T) {
		t.Parallel()

		for way, read := range ways {
			f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					answerUnsized(w, nil)

					return
				}

				if first, _ := asked(t, r, len(body)); first == 500 {
					answerPartOfUnknown(w, body, 500, 529)
				} else {
					answerUnsized(w, body[:510])
				}
			})

			if got, err := read(f, 500, 100); !errors.Is(err, io.ErrUnexpectedEOF) || !bytes.Equal(got, body[500:530]) {
				t.Errorf("%s from 500 on = %d bytes, %v, want the 30 that came and io.ErrUnexpectedEOF", way, len(got), err)
			}
		}
	})

	t.Run("read past its end", func(t *testing.T) {
		t.Parallel()

		f := openRanged(t.Context(), t, func(w http.ResponseWriter, _ *http.Request) { answerUnsized(w, body) })

		p := make([]byte, 100)
		if n, err := f.ReadAt(p, 950); n != 50 || !errors.Is(err, io.EOF) || !bytes.Equal(p[:n], body[950:]) {
			t.Errorf("ReadAt(950) = %d, %v, want the last 50 bytes and io.EOF", n, err)
		}

		if n, err := f.ReadAt(p, 1500); n != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("ReadAt(1500) = %d, %v, want 0 and io.EOF", n, err)
		}
	})
}

// TestHTTPProbeReadsTheSizeRight: where a file's size comes from when the HEAD
// does not say it.
func TestHTTPProbeReadsTheSizeRight(t *testing.T) {
	t.Parallel()

	refuse := func(w http.ResponseWriter) { w.WriteHeader(http.StatusMethodNotAllowed) }
	silent := func(http.ResponseWriter) {}
	zero := func(w http.ResponseWriter) { w.Header().Set("Content-Length", "0") }

	for _, tc := range []struct {
		name string
		head func(http.ResponseWriter)
		get  func(http.ResponseWriter)
		want int64 // -1 for unknown

		headRefused bool
	}{
		{"from a range's total", refuse, func(w http.ResponseWriter) { answerPart(w, payload(1000), 0, 0, 1) }, 1000, true},
		{"from the whole file", refuse, func(w http.ResponseWriter) { answerWhole(w, payload(1000), 1000) }, 1000, true},
		{"not from one byte's length", refuse, func(w http.ResponseWriter) {
			w.Header().Set("Content-Range", "bytes 0-0/*")
			w.Header().Set("Content-Length", "1")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("a"))
		}, -1, true},
		{"not from a part that is not named", refuse, func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", "1")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("a"))
		}, -1, true},
		{"a HEAD that counts no body", zero, func(w http.ResponseWriter) { answerPart(w, payload(1000), 0, 0, 1) }, 1000, false},
		{"an empty file", zero, func(w http.ResponseWriter) { answerWhole(w, nil, 0) }, 0, false},
		{"an empty file has no first byte", zero, func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		}, 0, false},
		{"not from a HEAD that has none of it", func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusAccepted)
		}, func(w http.ResponseWriter) { answerPart(w, payload(1000), 0, 0, 1) }, 1000, true},
		{"a refusal says nothing", silent, func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"of the `+r.Method+`"`)

				if r.Method == http.MethodHead {
					tc.head(w)

					return
				}

				tc.get(w)
			})

			// Of an object the HEAD described, the one byte's headers say less.
			from := "of the HEAD"
			if tc.headRefused {
				from = "of the GET"
			}

			if info, err := f.Stat(); err != nil || ETag(info) != from {
				t.Errorf("Stat = %v, %v, want the ETag %s", info, err, from)
			}

			if got := f.version.length(); got != tc.want {
				t.Errorf("size %d, want %d", got, tc.want)
			}

			if info, err := f.Stat(); err != nil || info.Size() != max(tc.want, 0) {
				t.Errorf("Stat = %v, %v, want a size of %d", info, err, max(tc.want, 0))
			}

			if tc.want != 0 {
				return
			}

			if n, err := f.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
				t.Errorf("Read of an empty file = %d, %v, want 0 and io.EOF", n, err)
			}

			if n, err := f.ReadAt(make([]byte, 1), 0); n != 0 || !errors.Is(err, io.EOF) {
				t.Errorf("ReadAt of an empty file = %d, %v, want 0 and io.EOF", n, err)
			}
		})
	}
}

// TestHTTPRedirectThatLeadsNowhereIsAnAnswer: net/http reports a redirect loop
// as it does a host that said nothing, with a *url.Error, which is what remote
// remembers a silent host by.
func TestHTTPRedirectThatLeadsNowhereIsAnAnswer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		location string
		status   int
		ends     string
	}{
		{"to itself", "/pub/" + rangedName, http.StatusFound, ": 302 Found: stopped after 10 redirects"},
		{"to nowhere", "", http.StatusMovedPermanently, ": 301 Moved Permanently"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.location != "" {
					w.Header().Set("Location", tc.location+"?key=5ec2e7")
				}

				w.WriteHeader(tc.status)
			}))
			t.Cleanup(srv.Close)

			fsys, err := OpenFS(strings.Replace(srv.URL, "://", "://astronomer:hunter2@", 1) + "/pub/")
			if err != nil {
				t.Fatalf("OpenFS: %v", err)
			}

			_, err = fs.Stat(fsys, rangedName)
			if !errors.Is(err, ErrHTTPStatus) {
				t.Fatalf("Stat = %v, want ErrHTTPStatus", err)
			}

			if silent, ok := errors.AsType[*url.Error](err); ok {
				t.Errorf("an answered request is reported as unanswered: %v", silent)
			}

			if answer, ok := errors.AsType[*statusError](err); !ok || answer.HTTPStatus() != tc.status {
				t.Errorf("error %v does not have the status %d", err, tc.status)
			}

			if want := "HEAD " + srv.URL + "/pub/" + rangedName + tc.ends; !strings.HasSuffix(err.Error(), want) {
				t.Errorf("error %q does not end in %q", err, want)
			}
		})
	}
}

func TestParseContentRange(t *testing.T) {
	t.Parallel()

	for header, want := range map[string]contentRange{
		"bytes 0-0/1":                     {0, 0, 1},
		"bytes 100-199/1000":              {100, 199, 1000},
		"BYTES 100-199/1000 ":             {100, 199, 1000},
		"bytes 100-199/*":                 {100, 199, -1},
		"bytes 0-9/9223372036854775807":   {0, 9, 1<<63 - 1},
		"":                                {-1, 0, 0},
		"bytes":                           {-1, 0, 0},
		"bytes */1000":                    {-1, 0, 0},
		"bytes 100-199":                   {-1, 0, 0},
		"bytes 100-199/":                  {-1, 0, 0},
		"bytes 100-199/many":              {-1, 0, 0},
		"bytes 100-/1000":                 {-1, 0, 0},
		"bytes -199/1000":                 {-1, 0, 0},
		"bytes 199-100/1000":              {-1, 0, 0},
		"bytes 900-1000/1000":             {-1, 0, 0},
		"bytes +100-199/1000":             {-1, 0, 0},
		"bytes 100-199/-1":                {-1, 0, 0},
		"bytes 0-9/9223372036854775808":   {-1, 0, 0},
		"items 100-199/1000":              {-1, 0, 0},
		"100-199/1000":                    {-1, 0, 0},
		"bytes 100-199/1000, 300-399/999": {-1, 0, 0},
	} {
		got, ok := parseContentRange(header)
		if ok != (want.first >= 0) || ok && got != want {
			t.Errorf("parseContentRange(%q) = %v, %v, want %v", header, got, ok, want)
		}
	}
}

// shrunkFile is a file that has become shorter since its size was read.
type shrunkFile struct {
	*bytes.Reader

	info httpInfo
}

func (f shrunkFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (shrunkFile) Close() error                 { return nil }

// shrunkFS serves one, whatever the name.
type shrunkFS struct {
	held []byte
	size int64
}

func (f shrunkFS) Open(name string) (fs.File, error) {
	return shrunkFile{bytes.NewReader(f.held), httpInfo{name: name, size: f.size}}, nil
}

// TestReaderAtRefusesAChunkTheFileNoLongerHas: the chunk used to be served
// padded with zeros, as the file's own bytes.
func TestReaderAtRefusesAChunkTheFileNoLongerHas(t *testing.T) {
	t.Parallel()

	held := payload(150)

	f, err := Open(t.Context(), shrunkFS{held: held, size: 300}, rangedName, WithChunkSize(100))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	defer func() { _ = f.Close() }()

	p := make([]byte, 200)

	n, err := f.ReadAt(p, 0)
	if n != 100 || !bytes.Equal(p[:n], held[:100]) || !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		t.Fatalf("ReadAt = %d, %v, want the chunk that is whole and io.ErrUnexpectedEOF", n, err)
	}

	if want := "it ends at byte 150 of 300"; !strings.Contains(err.Error(), want) {
		t.Errorf("error %q does not say that %s", err, want)
	}
}

// faults are the ways the servers of the model test misbehave, each given the
// range asked for, what to do well, and the server's own randomness.
type fault func(w http.ResponseWriter, body []byte, first, last int, rng *rand.Rand)

// TestHTTPReadsMatchBytesReader runs random sequences of Read, Seek and ReadAt
// on a file over HTTP beside a [bytes.Reader] over the same bytes. A server that
// does nothing wrong gives the same results to the byte and the error. From any
// other, every result is the reader's own or an error, and what came before the
// error is the reader's own too.
func TestHTTPReadsMatchBytesReader(t *testing.T) {
	t.Parallel()

	const size, steps = 40_000, 400

	whole := func(w http.ResponseWriter, body []byte, _, _ int, _ *rand.Rand) { answerWhole(w, body, size) }
	part := func(w http.ResponseWriter, body []byte, first, last int, _ *rand.Rand) {
		answerPart(w, body, first, last, size)
	}
	unsized := func(w http.ResponseWriter, body []byte, _, _ int, _ *rand.Rand) { answerUnsized(w, body) }

	cutOff := func(w http.ResponseWriter, body []byte, first, last int, rng *rand.Rand) {
		answerPart(w, body, first, last, rng.IntN(last-first+1))
	}
	cutOffWhole := func(w http.ResponseWriter, body []byte, _, _ int, rng *rand.Rand) {
		answerWhole(w, body, rng.IntN(size))
	}
	endedEarly := func(w http.ResponseWriter, body []byte, _, _ int, rng *rand.Rand) {
		answerUnsized(w, body[:rng.IntN(size)])
	}
	wrongRange := func(w http.ResponseWriter, body []byte, first, _ int, rng *rand.Rand) {
		other := (first + 1 + rng.IntN(size-1)) % size
		answerPart(w, body, other, other+rng.IntN(size-other), size)
	}
	otherVersion := func(w http.ResponseWriter, body []byte, first, last int, _ *rand.Rand) {
		w.Header().Set("ETag", `"v2"`)
		answerPart(w, bytes.ToUpper(body), first, last, size)
	}
	pieces := func(w http.ResponseWriter, body []byte, first, last int, rng *rand.Rand) {
		answerPart(w, body, first, min(last, first+rng.IntN(size/10)), size)
	}
	piecesOfUnknown := func(w http.ResponseWriter, body []byte, first, last int, rng *rand.Rand) {
		answerPartOfUnknown(w, body, first, min(last, first+rng.IntN(size/10)))
	}
	goesOn := func(w http.ResponseWriter, body []byte, _, _ int, _ *rand.Rand) {
		answerUnsized(w, append(bytes.Clone(body), "and more"...))
	}

	for _, tc := range []struct {
		name    string
		good    fault
		bad     []fault
		unsized bool // the server never says how long the file is
	}{
		{name: "with ranges", good: part},
		{name: "without ranges", good: whole},
		{name: "without ranges or sizes", good: unsized, unsized: true},
		{name: "a piece at a time", good: pieces},
		{name: "a piece at a time, without sizes", good: piecesOfUnknown, unsized: true},
		{name: "cutting bodies off", good: part, bad: []fault{cutOff}},
		{name: "cutting whole bodies off", good: whole, bad: []fault{cutOffWhole, endedEarly}},
		{name: "with wrong ranges", good: part, bad: []fault{wrongRange}},
		{name: "of two versions", good: part, bad: []fault{otherVersion}},
		{name: "with all of it", good: pieces, bad: []fault{whole, cutOff, cutOffWhole, endedEarly, wrongRange, otherVersion, goesOn}},
	} {
		for _, chunked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/chunked=%v", tc.name, chunked), func(t *testing.T) {
				t.Parallel()

				body := payload(size)

				var (
					mu   sync.Mutex
					rng  = rand.New(rand.NewPCG(1385, 1)) // the server's
					read bool                             // whether f has given a byte, of the version it is held to
				)

				raw := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("ETag", `"v1"`)

					if r.Method == http.MethodHead {
						if !tc.unsized {
							w.Header().Set("Content-Length", strconv.Itoa(size))
						}

						return
					}

					first, last := asked(t, r, size)

					mu.Lock()
					defer mu.Unlock()

					answer := tc.good
					if read && len(tc.bad) > 0 && rng.IntN(3) == 0 {
						answer = tc.bad[rng.IntN(len(tc.bad))]
					}

					answer(w, body, first, last, rng)
				})

				var f File = raw

				if chunked {
					var err error
					if f, err = Open(t.Context(), raw.fsys, rangedName, WithChunkSize(4096), WithCachedChunks(3)); err != nil {
						t.Fatalf("Open: %v", err)
					}

					defer func() { _ = f.Close() }()
				}

				if n, err := f.ReadAt(make([]byte, 1), 0); n != 1 || err != nil {
					t.Fatalf("the first ReadAt = %d, %v", n, err)
				}

				mu.Lock()
				read = true
				mu.Unlock()

				m := model{t: t, f: f, body: body, unsized: tc.unsized, rng: rand.New(rand.NewPCG(1385, 2))}
				for range steps {
					m.step()
				}

				if m.right == 0 {
					t.Error("no read was answered")
				}

				if faulty := len(tc.bad) > 0; faulty != (m.failed > 0) {
					t.Errorf("%d reads failed and %d did not", m.failed, m.right)
				}
			})
		}
	}
}

// model runs random operations on f and holds each to what a [bytes.Reader] over
// body does.
type model struct {
	t       *testing.T
	f       File
	body    []byte
	unsized bool
	rng     *rand.Rand

	pos           int // of Read and Seek
	right, failed int // the reads that ended well, and those that did not
}

func (m *model) step() {
	m.t.Helper()

	size := len(m.body)
	want := bytes.NewReader(m.body)
	_, _ = want.Seek(int64(m.pos), io.SeekStart)

	p := make([]byte, m.rng.IntN(9000))

	switch m.rng.IntN(4) {
	case 0:
		whence := m.rng.IntN(3)
		off := int64(m.rng.IntN(2*size+200) - size - 100)

		if whence == io.SeekStart {
			off = int64(m.rng.IntN(size+200) - 20)
		}

		got, gotErr := m.f.Seek(off, whence)

		if whence == io.SeekEnd && m.unsized {
			if !errors.Is(gotErr, errSizeUnknown) {
				m.t.Fatalf("Seek from the end of a file of unknown size = %d, %v", got, gotErr)
			}

			return
		}

		pos, err := want.Seek(off, whence)
		if (err == nil) != (gotErr == nil) || err == nil && got != pos {
			m.t.Fatalf("Seek(%d, %d) from %d = %d, %v, want %d, %v", off, whence, m.pos, got, gotErr, pos, err)
		}

		if err == nil {
			m.pos = int(pos)
		}
	case 1:
		off := m.rng.IntN(size + 100)
		q := make([]byte, len(p))
		n, err := want.ReadAt(q, int64(off))

		got, gotErr := m.f.ReadAt(p, int64(off))
		m.check(fmt.Sprintf("ReadAt(%d bytes, %d)", len(p), off), p[:got], gotErr, q[:n], err)

		// Unlike Read, it is not free to return less.
		if gotErr == nil && got != len(p) {
			m.t.Fatalf("ReadAt(%d bytes, %d) = %d, nil", len(p), off, got)
		}

		if errors.Is(gotErr, io.EOF) && got != n {
			m.t.Fatalf("ReadAt(%d bytes, %d) = %d, io.EOF, want %d", len(p), off, got, n)
		}
	default:
		n, err := m.f.Read(p)
		m.check(fmt.Sprintf("Read(%d bytes) at %d", len(p), m.pos), p[:n], err, m.body[min(m.pos, size):], io.EOF)

		if err == nil && n == 0 && len(p) > 0 {
			m.t.Fatalf("Read(%d bytes) at %d = 0, nil", len(p), m.pos)
		}

		m.pos += n

		if errors.Is(err, io.EOF) && m.pos < size {
			m.t.Fatalf("Read = io.EOF at %d of %d", m.pos, size)
		}
	}
}

// check counts one read that gave got and err, and fails the test when either
// is neither the model's, want and wantErr, nor owned up to by err.
func (m *model) check(op string, got []byte, err error, want []byte, wantErr error) {
	m.t.Helper()

	if !bytes.HasPrefix(want, got) {
		m.t.Fatalf("%s = %d bytes that are not the file's, %v", op, len(got), err)
	}

	switch {
	case err == nil:
		m.right++
	case errors.Is(err, io.EOF):
		if !errors.Is(wantErr, io.EOF) {
			m.t.Fatalf("%s = %d, %v, want %v", op, len(got), err, wantErr)
		}

		m.right++
	default:
		m.failed++
	}
}

// TestHTTPFileReadsConcurrently: ReadAt beside a Read, with what the answers say
// of the version still to be learned. The race detector is the assertion for
// the state they share.
func TestHTTPFileReadsConcurrently(t *testing.T) {
	t.Parallel()

	body := payload(100_000)

	f := openRanged(t.Context(), t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || r.Header.Get("Range") == "bytes=0-0" {
			answerUnsized(w, nil)

			return
		}

		w.Header().Set("ETag", `"v1"`)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
	})

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Go(func() {
			p := make([]byte, 1000)

			for j := range 20 {
				off := (i*20 + j) * 600
				if n, err := f.ReadAt(p, int64(off)); n != len(p) || err != nil || !bytes.Equal(p, body[off:off+n]) {
					t.Errorf("ReadAt(%d) = %d, %v", off, n, err)
				}
			}
		})
	}

	if got, err := io.ReadAll(f); err != nil || !bytes.Equal(got, body) {
		t.Errorf("ReadAll = %d bytes, %v, want the file", len(got), err)
	}

	wg.Wait()
}
