// Package dryrun provides deterministic host executable observations.
package dryrun

import "github.com/awrenn/vm/internal/clients/hostcheck"

type Client struct{ ChecksValue []hostcheck.Check }

var _ hostcheck.Client = (*Client)(nil)

func New(checks []hostcheck.Check) *Client {
	return &Client{ChecksValue: append([]hostcheck.Check(nil), checks...)}
}
func (c *Client) Inspect() []hostcheck.Check { return append([]hostcheck.Check(nil), c.ChecksValue...) }
