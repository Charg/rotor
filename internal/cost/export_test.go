package cost

// Listings counts the times x listed projects/.
func (x *Index) Listings() int { return x.listings }

// Counts are the Find and Summarize calls c made.
func (c *SpendCache) Counts() (finds, summaries int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.finds, c.summaries
}
