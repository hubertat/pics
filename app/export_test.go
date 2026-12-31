package app

import "os"

// What the tests of package app_test, which serve with package web, need from inside.
var (
	NewApp    = newApp
	WriteCard = writeCard
	PingWait  = &pingWait
)

// BreakIndex makes every further update of a day fail.
func (a *App) BreakIndex() { a.ix = failingIndex{a.ix} }

// Children lists the ssh processes that c has started.
func (c *Client) Children() (all []*os.Process) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, conn := range c.conns {
		all = append(all, conn.cmd.Process)
	}
	return all
}
