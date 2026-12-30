// Package remote is astrogo's I/O boundary: a registry of every external
// endpoint the library can reach, the download policy every bulk download
// asks, and the cache all fetched data lands in.
//
// It owns policy, and it is the only package a caller imports. Moving bytes
// belongs to two subpackages internal to it, split by what is being
// addressed rather than by protocol:
//
//   - remote/file — byte-addressable resources with a stable identity, a
//     size, and range semantics. SPK kernels, IERS bulletins, catalog CSVs,
//     GeoTIFF bundles. A file on http is a file with an http backend, not
//     an API.
//   - remote/api — request/response services whose returned document
//     depends on the query. SIMBAD, VizieR, Gaia, MAST, CelesTrak, FINK,
//     JPL SBDB and Horizons.
//
// Neither is importable from outside remote/, and that is a test rather
// than a convention. Everything they do is here: [FS], [File], [OpenFS],
// [Open], [WriteFile], [RemoveFile] and [Schemes] for files, and the
// [Client.Get], [Client.GetJSON], [Client.PostForm] and [Client.PostJSON]
// request methods, with [HTTPError] and [RetryPolicy], for services. A
// missing object is errors.Is(err, fs.ErrNotExist), as anywhere else in Go.
// A caller reaching a subpackage directly would be going around the gate
// below, which is not a shortcut — it is a program that ignores
// [SetOffline] at one call site and reports nothing.
//
// # One policy, or one per component
//
// Everything below — offline mode, the download policy, endpoint overrides,
// the cache location — is a policy, and [Client] is that policy as a value. The
// package-level functions operate on [Default], the way net/http's
// package-level Get operates on http.DefaultClient, so a program with a single
// policy writes exactly what it always wrote. A binary whose components want
// different ones builds them:
//
//	prefetch := remote.NewClient() // downloads what it is asked for
//
//	serve := remote.NewClient()
//	serve.SetOffline(true)
//
// Every function documented below has a [Client] method of the same name.
//
// # Endpoints
//
// Every service astrogo can contact is an [EndpointID] — there are no
// hidden hosts. Inspect them with [Endpoints], block one with [Disable],
// point one at a mirror with [SetURL], cut all network access with
// [SetOffline], which leaves an endpoint on this machine reachable.
// [URL] is the single gate every call site passes through, so those three
// controls apply uniformly to files and APIs alike.
//
// An endpoint's [Endpoint.Mirrors] are asked in turn when its own host is not
// serving: no answer, a redirect that leads nowhere, a 404 or a 405, or a 429 or
// a 5xx after its retries, and asked without the endpoint's token. A mirror that
// has only a part of the API lists it in [Mirror.Serves], and is asked only for a
// [PostForm] that says it needs nothing else. SIMBAD carries the CfA and IDIA
// copies, and each Gaia archive two of ESA, Gaia@AIP and ARI Heidelberg. ARI has
// DR4 alone, so only a query sent with the need "gaiadr4" reaches it.
// The mirrors of a file are asked whatever its own host answered, a 403 or another
// file than the one on record included; see [GetFile]. The SFD dust map has one.
// [SetURL] clears them, since a URL you chose is the one you want, and takes
// any URL [OpenFS] understands, including its two portable wrappers: ?prefix=
// scopes into a subdirectory, and ?key= serves one exact object under
// whatever name astrogo asks for:
//
//	remote.SetURL(remote.IERSFinals2000A, "https://mirror.example/archive?key=2026-08/eop-dump.dat")
//
// # Scoped changes
//
// [Capture] snapshots the endpoints' configuration, the download policy,
// offline mode and the data directory, and [Scope.Restore], or [WithScope],
// puts back exactly that: a test cleans up with
// t.Cleanup(remote.Capture().Restore). [Reset] restores the defaults instead,
// which also undoes what a wider scope, such as a package's TestMain, set.
//
// # Downloads
//
// A call that needs a file downloads it the first time, and caches it: a JPL
// provider whose kernel is missing fetches it, of any size. Every download is
// logged at Warn, which the default logger shows, naming the endpoint, the
// object and its size; a cache hit logs nothing.
//
// [SetPolicy] decides otherwise. Every download asks the policy first, once
// against the endpoint's registered estimate before any request and again,
// when it is another one, against the size the source actually reports, and a
// refusal is [ErrDownloadDenied] naming the file, its size and its source:
//
//	remote.SetPolicy(func(ep remote.Endpoint, size int64) error {
//		if size > 500<<20 {
//			return fmt.Errorf("%d bytes is over the 500 MB this program allows", size)
//		}
//
//		return nil
//	})
//
// An API call is not a download, and the policy is never asked about it — the
// request is the documented purpose of the method making it. The exception is
// [JPLHorizonsSPK], whose response carries a whole kernel; it is a separate
// endpoint from [JPLHorizons] so that the policy sees kernel generation
// without also seeing name resolution.
//
// # Where data lives
//
// Everything astrogo caches lives under one location, set by [SetDataDir]
// or the ASTROGO_CACHE_DIR environment variable, defaulting to
// os.UserCacheDir()/astrogo. It is a filesystem URL, not an OS path:
//
//	remote.SetDataDir("file:///data/astrogo?create_dir=true")
//	remote.SetDataDir("mem://scratch")       // for a test, or a cache that never lands
//
// Nothing in astrogo assumes the cache is local disk. [CacheDir] returns an
// [FS] and a key prefix; [GetFile] returns an [FS] and a key. There is no API
// anywhere that takes an OS path, and no local-only fast path — a cache on
// any scheme with a registered backend behaves identically.
//
// [CacheContents] lists what the cache holds, one [CachedObject] per key with
// the bytes it takes and when it was written, and [EvictCached] removes one
// key, so the next call that needs it fetches it again. An eviction never
// waits for a download of the key in progress: it is refused with
// [ErrCacheBusy].
//
// # Fetching
//
// [GetFile] is the one entry point for file content. It resolves the
// source and the cache through the same opener, reuses a cached copy (on
// existence alone for immutable content, after an ETag check for
// [Endpoint.Mutable] content when the caller may download), and on a
// miss downloads under a cross-process lock, staging the bytes and
// validating them before anything appears at the cache key.
//
// A source that is busy, fails or cuts the transfer off is asked again under the
// client's [RetryPolicy], as an API is, within [Endpoint.DownloadTimeout]. One that
// gives no answer at all is asked once, and remembered: until the cooldown of
// [Client.SetUnreachableCooldown] ends it is not asked again, and a call that has no
// other host to turn to fails at once with [ErrUnreachable].
//
// A transfer that is cut off keeps what arrived, and the next attempt asks for
// the rest alone, when the source proves that it is the rest of the same file;
// [github.com/TuSKan/astrogo/remote/file.ResumeTag] says what proves it. One whose
// hash is on record ([Endpoint.SHA256]) needs no proof, since the whole is checked,
// and goes on from what any of its hosts left. Any other file is fetched from its
// start. A source that does not support ranges
// sends the whole file, and the bytes that are already here are skipped.
//
// A copy is cached only when it has the length the source gave, if it gave one. A
// file that changes while it is downloaded fails the call, or has it start over,
// when the source shows the change by its ETag, its Last-Modified or its size. Of
// a source that shows it by none of them a copy can hold two versions, which only
// [WithValidate] or [WithRead] can find. A file whose hash is on record
// ([Endpoint.SHA256]) is that file, whichever host sent it, or is not cached.
//
// The policy is asked before any request. A caller whose policy refuses is
// served what is cached, mutable or not, as offline mode serves it, and
// refused only when nothing is: it could not download a newer copy, so asking
// the source whether there is one would only cost it.
//
// A Mutable copy whose source cannot be asked whether it is current, because
// the source gives no answer within the endpoint's download timeout or
// answers with an error, is served the same way, after that one question.
// A machine with a cache and no network therefore works without
// [SetOffline], at the cost of one timeout per question; SetOffline asks
// nothing. [WithoutCacheFallback] turns all of these fallbacks off.
//
// # Offline and air-gapped deployments
//
// Pre-seed the cache with the objects you need, then:
//
//	remote.SetOffline(true)
//
// Every fetch checks the cache before the network, so a pre-seeded
// deployment never dials out even without SetOffline. See the README's
// "Data downloads & offline usage" for the full table of files, sizes and
// cache keys.
//
// # Concurrency
//
// A [Client] is safe for concurrent use, and so are the package-level
// functions, which act on [Default]. A [File] from [Open] may be read with
// ReadAt from any number of goroutines at once; its Read and Seek move one
// offset, as an os.File's do.
package remote
