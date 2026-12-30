---
type: Added
pr: 1406
---
**`remote.Endpoint.SHA256` holds the hash of files whose content is known.** A download that is not that file is refused and never cached, whichever host sent it. The two SFD dust maps have theirs, so `SetURL` can name another copy of them but not another map.
