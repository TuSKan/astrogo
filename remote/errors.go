package remote

import (
	"errors"

	"github.com/TuSKan/astrogo/remote/api"
)

// Sentinel errors returned by the registry gate and download pipeline.
// Match with errors.Is.
var (
	// ErrOffline is returned by URL (and everything built on it) for an
	// endpoint whose URL reaches the network while offline mode is active —
	// see SetOffline.
	ErrOffline = errors.New("remote: offline mode enabled")

	// ErrEndpointDisabled is returned when the requested endpoint has been
	// disabled via Disable.
	ErrEndpointDisabled = errors.New("remote: endpoint disabled")

	// ErrUnknownEndpoint is returned for an EndpointID not present in the
	// registry.
	ErrUnknownEndpoint = errors.New("remote: unknown endpoint")

	// ErrDownloadDenied is returned when the download policy set with
	// SetPolicy refuses a file download. The wrapped message states the
	// file, its size, its source and the policy's reason.
	ErrDownloadDenied = errors.New("remote: download denied")

	// ErrDownloadFailed indicates a download's HTTP exchange or local
	// write failed after the download policy allowed it. A copy that arrived
	// and that [WithValidate] or [WithRead] refused is not one: that error is
	// the check's own.
	//
	// When a server refused the request, the error also matches
	// fs.ErrNotExist (404, 410) or fs.ErrPermission (401, 403), and carries the
	// status itself, as [HTTPError] does for an API call. That of a file asked of
	// several hosts matches what any of them said, but fs.ErrNotExist only when all
	// did. Read the status through the interface both have:
	//
	//	var status interface{ HTTPStatus() int }
	//	if errors.As(err, &status) && status.HTTPStatus() >= 500 {
	//		// The server failed. The file may well be there: try later.
	//	}
	ErrDownloadFailed = errors.New("remote: download failed")

	// ErrRejectedSource is returned by GetFile when the source still serves a
	// version whose copy this client already refused, through [WithRead] or
	// [WithValidate], or for its hash ([Endpoint.SHA256]). Nothing was
	// downloaded from it, since the same bytes would fail the same way. The wrapped
	// message carries the earlier failure. A new version at the source, or a new
	// client, fetches again. Where the caller's check refused the file on record
	// itself, only a new client does, and no source is asked.
	ErrRejectedSource = errors.New("remote: source still serves a refused copy")

	// ErrRetriable marks a failure that was retried and failed anyway, of an API
	// call as of a download.
	//
	// It is wrapped around the last attempt's error when the client's retry policy
	// would have retried that failure: the attempts or the time ran out, or retries
	// are off. A host that gave no answer is [ErrUnreachable] instead, but for a
	// download whose source had answered an earlier request of the call.
	//
	// The point is that a caller can tell the two kinds of non-2xx apart:
	//
	//	_, err := client.Get(ctx, id, path, nil)
	//	switch {
	//	case errors.Is(err, remote.ErrRetriable), errors.Is(err, remote.ErrUnreachable):
	//		// The service was busy or broken and we gave up, or it gave no
	//		// answer at all. Worth trying later, and worth reporting as an
	//		// outage rather than a mistake.
	//	case err != nil:
	//		// A 404, a malformed query, a rejected token. Trying again will
	//		// produce exactly the same answer.
	//	}
	//
	// The attempt's own error is wrapped rather than replaced, so errors.As still
	// reaches an API's *api.HTTPError, with its status and body, and a download's
	// status as [ErrDownloadFailed] shows.
	//
	// Which statuses qualify is [github.com/TuSKan/astrogo/remote/api.RetryPolicy]'s
	// decision; [github.com/TuSKan/astrogo/remote/api.DefaultRetryPolicy] is the
	// answer without one.
	//
	// The value is remote/api's own, so errors.Is matches whichever name a
	// caller reached for.
	ErrRetriable = api.ErrRetriable

	// ErrNotFileEndpoint is returned by GetFile for an endpoint
	// registered as KindAPI, which has no cache directory or download path.
	ErrNotFileEndpoint = errors.New("remote: not a file endpoint")

	// ErrCacheNameRequired is returned by GetFile when both name and
	// WithCacheName are empty, leaving no cache filename to resolve.
	ErrCacheNameRequired = errors.New("remote: name or WithCacheName required")

	// ErrCacheBusy is returned by EvictCached for a key a download is
	// writing at that moment, in this process or another. Nothing is
	// removed; the eviction can be asked again once the download ends.
	ErrCacheBusy = errors.New("remote: a download of the key is in progress")
)
