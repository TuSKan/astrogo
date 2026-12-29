package remote

import (
	"errors"
	"io/fs"
	"path"
	"strings"
)

// sourceVersion is one version of a file: the URL it came from, its endpoint's with
// its name, and the ETag it had there. A file whose SHA-256 is on record is the
// same one wherever it came from, and has its hash in place of both.
type sourceVersion struct {
	url  string
	etag string
}

// recordedVersion is the version of the file whose SHA-256 on record is sum.
func recordedVersion(sum string) sourceVersion { return sourceVersion{etag: "sha256:" + sum} }

// rejection is a version whose copy was refused, by a [WithRead] read, a
// [WithValidate] check or the hash on record: the ETag it had, and what the
// refusal said.
type rejection struct {
	etag  string
	cause string
}

// rejectedFile is what a rejection is recorded against: a cached object, in one
// of the data directories this client is pointed at in its lifetime, and the URL
// it was fetched from. The cache key alone would let a rejection made against
// one cache refuse a fetch into another, and one file's refuse another's, of
// another source or of the same, which [WithCacheName] can have two of under one
// key.
type rejectedFile struct{ dir, cacheKey, url string }

// reject records that version v of cacheKey was refused for cause. A version with
// no ETag cannot be recognized again, so it is not recorded and the next call
// fetches it again. Nor is one recorded whose copy the cache could not give, which
// says nothing of what is in it.
func (c *Client) reject(cacheKey string, v sourceVersion, cause error) {
	if v.etag == "" || cacheFailed(cause, cacheKey) {
		return
	}

	file := rejectedFile{c.DataDirURL(), cacheKey, v.url}

	c.rejectedMu.Lock()
	defer c.rejectedMu.Unlock()

	if c.rejected == nil {
		c.rejected = make(map[rejectedFile]rejection)
	}

	c.rejected[file] = rejection{etag: v.etag, cause: cause.Error()}
}

// cacheFailed reports whether err, with which a check refused the copy under
// cacheKey, is that of a cache which failed to give it. The error of a file that
// cannot be opened or read names that file, by its key, that of its partial or a
// path of the disk. One that names another, such as a member that an archive
// lacks, is about the content.
func cacheFailed(err error, cacheKey string) bool {
	fault, ok := errors.AsType[*fs.PathError](err)

	return ok && strings.Contains(fault.Path, path.Base(cacheKey))
}

// rejection reports whether version v of cacheKey is one this client refused, and
// what the refusal said.
func (c *Client) rejection(cacheKey string, v sourceVersion) (rejection, bool) {
	if v.etag == "" {
		return rejection{}, false
	}

	file := rejectedFile{c.DataDirURL(), cacheKey, v.url}

	c.rejectedMu.Lock()
	defer c.rejectedMu.Unlock()

	r, ok := c.rejected[file]

	return r, ok && sameVersion(r.etag, v.etag)
}

// forgetRejection drops what was recorded against cacheKey from url, once a
// different version of it has been fetched from there.
func (c *Client) forgetRejection(cacheKey, url string) {
	file := rejectedFile{c.DataDirURL(), cacheKey, url}

	c.rejectedMu.Lock()
	defer c.rejectedMu.Unlock()

	delete(c.rejected, file)
}
