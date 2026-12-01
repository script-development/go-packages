package lookalike

import "time"

type Client struct{ Timeout time.Duration }

func reset(c *Client) {
	c.Timeout = 0
}
