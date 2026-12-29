package remote

// SetEndpoint puts ep in this client's registry in place of the one with its
// ID. A test needs it to serve an endpoint's mirrors from servers of its own,
// since [Client.SetURL] clears them.
func (c *Client) SetEndpoint(ep Endpoint) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.endpoints[ep.ID] = ep
}
