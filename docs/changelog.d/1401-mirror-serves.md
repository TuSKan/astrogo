---
type: Changed — BREAKING
pr: 1401
---
**A mirror says what it serves.** `remote.Endpoint.Mirrors` is a `[]remote.Mirror`: write `{URL: "https://…"}` for each string. A mirror whose `Serves` is set is asked only for a request that names what it needs, in the new last arguments of `remote.PostForm` and `remote.Client.PostForm`. A Gaia DR4 query sent with either has to name `"gaiadr4"`, or it no longer falls back to ARI Heidelberg.
