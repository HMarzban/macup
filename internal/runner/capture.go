package runner

import "bytes"

const truncatedMarker = "[... output truncated ...]\n"

// cappedCapture keeps the start and the end of a stream within max bytes, so
// the error a tool prints last survives. Cuts fall between lines where the
// stream has them, so redaction never sees half a secret. It is not safe for
// concurrent use.
type cappedCapture struct {
	max     int
	head    []byte
	tail    []byte
	dropped bool
}

func (c *cappedCapture) tailMax() int { return c.max / 4 }
func (c *cappedCapture) headMax() int { return c.max - c.tailMax() - len(truncatedMarker) - 1 }

func (c *cappedCapture) Write(p []byte) (int, error) {
	n := len(p)
	if room := c.headMax() - len(c.head); room > 0 {
		k := min(room, len(p))
		c.head = append(c.head, p[:k]...)
		p = p[k:]
	}
	c.tail = append(c.tail, p...)
	// Trim in batches so a chatty command doesn't pay a copy per write.
	if keep := c.tailMax() + len(truncatedMarker) + 1; len(c.tail) > 2*keep {
		c.tail = append(c.tail[:0], c.tail[len(c.tail)-keep:]...)
		c.dropped = true
	}
	return n, nil
}

func (c *cappedCapture) String() string {
	if !c.dropped && len(c.head)+len(c.tail) <= c.max {
		return string(c.head) + string(c.tail)
	}
	head, tail := c.head, c.tail
	if len(tail) > c.tailMax() {
		tail = tail[len(tail)-c.tailMax():]
	}
	if i := bytes.LastIndexByte(head, '\n'); i >= 0 {
		head = head[:i+1]
	}
	// A tail with no line break starts mid-line: drop it rather than guess.
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	} else {
		tail = nil
	}
	sep := ""
	if len(head) > 0 && head[len(head)-1] != '\n' {
		sep = "\n"
	}
	return string(head) + sep + truncatedMarker + string(tail)
}
