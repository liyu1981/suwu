package todomd

import (
	"fmt"
	"sort"
	"strings"
)

// The write side of the board. `TODO.md` is ordinary markdown that other tools
// and other people read, so a save replaces only the marker and text bytes of
// the tickets it touches: prose, code fences, list styling, line endings and
// trailing spaces all keep their bytes.

// Update changes one existing ticket. A nil field is left alone, so a status
// flip and a text edit can travel in the same batch without either inventing a
// value for the other.
type Update struct {
	ID     string  `json:"id"`
	Status *Status `json:"status,omitempty"`
	Text   *string `json:"text,omitempty"`
}

// Create appends a new ticket to the end of the file.
type Create struct {
	Text   string `json:"text"`
	Status Status `json:"status"`
}

// Ops is one POST body's worth of changes.
type Ops struct {
	Updates []Update `json:"updates,omitempty"`
	Creates []Create `json:"creates,omitempty"`
	Deletes []string `json:"deletes,omitempty"`
}

// Empty reports whether there is nothing to write, so the client can skip a
// request and the server can skip a file.
func (o Ops) Empty() bool {
	return len(o.Updates) == 0 && len(o.Creates) == 0 && len(o.Deletes) == 0
}

// Text bounds: a ticket is one line of prose, not a document.
const (
	maxTicketBytes = 64 << 10 // 64 KiB per ticket
)

type replacement struct {
	start, end int
	with       []byte
}

// Apply returns md with ops applied. It never rewrites anything else.
//
// The rules the plan pins down:
//   - every referenced id must exist in items, else the whole batch fails;
//   - a ticket cannot be updated and deleted in the same batch;
//   - ticket text is one line: a newline would silently split the ticket;
//   - edits are applied back-to-front so earlier offsets stay valid, and any
//     overlap between two edits is a bug, not a merge.
func Apply(md []byte, items []Item, ops Ops) ([]byte, error) {
	if ops.Empty() {
		return md, nil
	}

	byID := make(map[string]Item, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	seenDelete := make(map[string]bool, len(ops.Deletes))
	for _, id := range ops.Deletes {
		seenDelete[id] = true
	}

	var repls []replacement

	for _, id := range ops.Deletes {
		it, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("unknown ticket %q", id)
		}
		if it.LineStart < 0 || it.RawEnd > len(md) || it.LineStart > it.RawEnd {
			return nil, fmt.Errorf("ticket %q has an out of range span", id)
		}
		end := it.RawEnd
		// Take the line terminator with the item, so removing the last ticket
		// of a list does not leave a blank bullet behind. Surrounding blank
		// lines are untouched.
		if end < len(md) && md[end] == '\r' && end+1 < len(md) && md[end+1] == '\n' {
			end += 2
		} else if end < len(md) && md[end] == '\n' {
			end++
		}
		repls = append(repls, replacement{start: it.LineStart, end: end})
	}

	for _, u := range ops.Updates {
		it, ok := byID[u.ID]
		if !ok {
			return nil, fmt.Errorf("unknown ticket %q", u.ID)
		}
		if seenDelete[u.ID] {
			return nil, fmt.Errorf("ticket %q is updated and deleted in the same batch", u.ID)
		}
		if u.Status == nil && u.Text == nil {
			continue
		}
		if u.Status != nil {
			if !u.Status.valid() {
				return nil, fmt.Errorf("unknown status %q", string(*u.Status))
			}
			if it.MarkerStart < 0 || it.MarkerEnd > len(md) || it.MarkerStart >= it.MarkerEnd {
				return nil, fmt.Errorf("ticket %q has no marker span", u.ID)
			}
			repls = append(repls, replacement{
				start: it.MarkerStart,
				end:   it.MarkerEnd,
				with:  []byte{u.Status.MarkerByte()},
			})
		}
		if u.Text != nil {
			text := *u.Text
			if len(text) > maxTicketBytes {
				return nil, fmt.Errorf("ticket %q text is over %d bytes", u.ID, maxTicketBytes)
			}
			if strings.ContainsAny(text, "\r\n") {
				return nil, fmt.Errorf("ticket %q text must be a single line", u.ID)
			}
			if it.TextStart < 0 || it.TextEnd > len(md) || it.TextStart > it.TextEnd {
				return nil, fmt.Errorf("ticket %q has an out of range text span", u.ID)
			}
			start, end := it.TextStart, it.TextEnd
			with := []byte(text)
			if text == "" {
				// Clearing takes the separator space with it, so the ticket goes
				// back to `- [ ]` rather than `- [ ] ` (or `- [ ]   ` when it
				// also carried a hard break, whose spaces sit after the span and
				// are kept).
				if it.MarkerEnd+1 <= end && it.MarkerEnd+1 <= len(md) {
					start = it.MarkerEnd + 1
				}
			} else if start == end && !hasSpaceBefore(md, start) {
				// An empty span right after `]` has no separator space to keep,
				// so one has to be written or the result is `- [ ]text`.
				with = append([]byte{' '}, with...)
			}
			repls = append(repls, replacement{start: start, end: end, with: with})
		}
	}

	if len(ops.Creates) > 0 {
		// A new ticket joins the head of the list rather than its tail: the
		// first task that survives this batch is where the list starts, so the
		// card lands at the top of the board and in the same place after the
		// save. With no task left to anchor on it falls back to the end of the
		// file.
		at, prefix, bullet := insertTarget(items, seenDelete)
		var extra []byte
		for _, c := range ops.Creates {
			if len(c.Text) > maxTicketBytes {
				return nil, fmt.Errorf("new ticket is over %d bytes", maxTicketBytes)
			}
			if strings.ContainsAny(c.Text, "\r\n") {
				return nil, fmt.Errorf("new ticket text must be a single line")
			}
			status := c.Status
			if status == "" {
				status = StatusOpen
			}
			if !status.valid() {
				return nil, fmt.Errorf("unknown status %q", string(status))
			}
			line := prefix + bullet + " [" + string(status.MarkerByte()) + "]"
			if c.Text != "" {
				line += " " + c.Text
			}
			extra = append(extra, line...)
			extra = append(extra, '\n')
		}
		if at < 0 {
			at = len(md)
		}
		repls = append(repls, replacement{start: at, end: at, with: extra})
		// A create leaves the file with a trailing newline, wherever it landed.
		// It is a separate zero-width edit at EOF so the mid-file insertion above
		// never has to touch the rest of the document.
		if len(md) > 0 && md[len(md)-1] != '\n' {
			repls = append(repls, replacement{start: len(md), end: len(md), with: []byte{'\n'}})
		}
	}

	return applyReplacements(md, repls)
}

// applyReplacements splices every edit in, back to front.
func applyReplacements(md []byte, repls []replacement) ([]byte, error) {
	sort.SliceStable(repls, func(i, j int) bool { return repls[i].start < repls[j].start })
	for i := 1; i < len(repls); i++ {
		if repls[i-1].end > repls[i].start {
			return nil, fmt.Errorf(
				"overlapping edits at bytes %d..%d and %d..%d",
				repls[i-1].start, repls[i-1].end, repls[i].start, repls[i].end)
		}
	}
	out := make([]byte, 0, len(md)+64)
	prev := 0
	for _, r := range repls {
		if r.start < prev || r.start > len(md) || r.end > len(md) || r.start > r.end {
			return nil, fmt.Errorf("edit at bytes %d..%d is out of range", r.start, r.end)
		}
		out = append(out, md[prev:r.start]...)
		out = append(out, r.with...)
		prev = r.end
	}
	out = append(out, md[prev:]...)
	return out, nil
}

// hasSpaceBefore reports whether the byte before pos is a space or tab, which
// is what makes an inserted text a valid task item.
func hasSpaceBefore(md []byte, pos int) bool {
	if pos <= 0 || pos > len(md) {
		return false
	}
	b := md[pos-1]
	return b == ' ' || b == '\t'
}

// insertTarget picks where new tickets go: the start of the first task this
// batch does not delete, so a create lands at the head of the list and shares
// its indentation and bullet. -1 means "no surviving task" and the caller falls
// back to the end of the file with a plain `- ` bullet.
//
// Anchoring on a surviving item also keeps a create from colliding with a
// delete of the current first ticket in the same batch: they would otherwise
// both want byte 0 of that line.
func insertTarget(items []Item, deleted map[string]bool) (at int, prefix, bullet string) {
	for _, it := range items {
		if deleted[it.ID] {
			continue
		}
		if it.Bullet == "" {
			return it.LineStart, it.Prefix, "-"
		}
		return it.LineStart, it.Prefix, it.Bullet
	}
	return -1, "", "-"
}

// valid reports whether s is one of the five statuses the vocabulary defines.
func (s Status) valid() bool {
	for _, known := range Statuses {
		if s == known {
			return true
		}
	}
	return false
}

// ValidateStatus reports whether a JSON status is one of the five, for the
// request handler's 400s.
func ValidateStatus(s Status) error {
	if s.valid() {
		return nil
	}
	return fmt.Errorf("unknown status %q", string(s))
}
