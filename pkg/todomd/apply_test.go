package todomd

import (
	"context"
	"strings"
	"testing"
)

// parse is the round-trip the server does: markdown -> items -> Apply -> markdown.
func parse(t *testing.T, p *Parser, md string) []Item {
	t.Helper()
	items, err := p.Tasks(context.Background(), []byte(md))
	if err != nil {
		t.Fatalf("Tasks: %v", err)
	}
	return items
}

// apply runs one batch and returns the new document as a string.
func apply(t *testing.T, p *Parser, md string, ops Ops) string {
	t.Helper()
	items := parse(t, p, md)
	out, err := Apply([]byte(md), items, ops)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return string(out)
}

func str(s string) *string  { return &s }
func stat(s Status) *Status { return &s }

// A status flip touches one byte and nothing else: the bullet, the indentation
// and the ticket text keep their bytes exactly.
func TestApplyStatusOnly(t *testing.T) {
	p := newTestParser(t)
	md := "# board\n\n- [ ] write the notes\n- [x] tagged\n"
	items := parse(t, p, md)

	out, err := Apply([]byte(md), items, Ops{
		Updates: []Update{{ID: items[0].ID, Status: stat(StatusDoing)}},
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	want := "# board\n\n- [/] write the notes\n- [x] tagged\n"
	if string(out) != want {
		t.Errorf("got %q\nwant %q", out, want)
	}
}

// An unknown marker is normalised only when the user picks a status; until
// then the file keeps it.
func TestApplyNormalisesUnknownMarker(t *testing.T) {
	p := newTestParser(t)
	md := "- [-] odd marker\n"
	items := parse(t, p, md)
	if len(items) != 1 {
		t.Fatalf("got %d items", len(items))
	}
	out := apply(t, p, md, Ops{Updates: []Update{{ID: items[0].ID, Status: stat(StatusDone)}}})
	if out != "- [x] odd marker\n" {
		t.Errorf("got %q", out)
	}
}

// A text edit replaces the text span only: inline markdown, the bullet, the
// indentation and any trailing hard-break spaces survive.
func TestApplyTextOnly(t *testing.T) {
	p := newTestParser(t)
	md := "intro\n\n  - [/] old **text** here  \n- plain\n"
	items := parse(t, p, md)

	out, err := Apply([]byte(md), items, Ops{
		Updates: []Update{{ID: items[0].ID, Text: str("new `code` text")}},
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	want := "intro\n\n  - [/] new `code` text  \n- plain\n"
	if string(out) != want {
		t.Errorf("got %q\nwant %q", out, want)
	}
}

// Status and text in one batch are two spans of the same line.
func TestApplyStatusAndText(t *testing.T) {
	p := newTestParser(t)
	md := "- [ ] one\n"
	items := parse(t, p, md)
	out := apply(t, p, md, Ops{
		Updates: []Update{{ID: items[0].ID, Status: stat(StatusBlocked), Text: str("two")}},
	})
	if out != "- [!] two\n" {
		t.Errorf("got %q", out)
	}
}

// A ticket with no text yet has an empty span right after `]`; writing into it
// must add the separator space or the result is not a task item any more.
func TestApplyTextIntoEmptyTicket(t *testing.T) {
	p := newTestParser(t)
	md := "- [ ]\n"
	items := parse(t, p, md)
	if len(items) != 1 {
		t.Fatalf("got %d items: %+v", len(items), items)
	}
	out := apply(t, p, md, Ops{Updates: []Update{{ID: items[0].ID, Text: str("fill me")}}})
	if out != "- [ ] fill me\n" {
		t.Errorf("got %q", out)
	}
	// Clearing a ticket back to nothing keeps the brackets intact.
	out = apply(t, p, out, Ops{Updates: []Update{{ID: parse(t, p, out)[0].ID, Text: str("")}}})
	if out != "- [ ]\n" {
		t.Errorf("cleared ticket = %q", out)
	}
}

// Creates append with the last ticket's bullet and indentation, and always end
// the file with exactly one newline.
func TestApplyCreate(t *testing.T) {
	p := newTestParser(t)

	t.Run("joins the head of the list it belongs to", func(t *testing.T) {
		// The only *task* is the indented one, so the new ticket joins that
		// list and lands in front of it — not at the tail of the file.
		md := "- first\n  - [/] nested\n"
		out := apply(t, p, md, Ops{Creates: []Create{{Text: "brand new"}}})
		want := "- first\n  - [ ] brand new\n  - [/] nested\n"
		if out != want {
			t.Errorf("got %q\nwant %q", out, want)
		}
		if strings.Count(out, "\n\n") != 0 {
			t.Errorf("create added a blank line: %q", out)
		}
	})

	t.Run("inserts at the head and still ends the file with a newline", func(t *testing.T) {
		md := "- [ ] only" // no trailing newline
		out := apply(t, p, md, Ops{Creates: []Create{{Text: "second", Status: StatusDone}}})
		if out != "- [x] second\n- [ ] only\n" {
			t.Errorf("got %q", out)
		}
		if !strings.HasSuffix(out, "\n") {
			t.Errorf("a create must leave a trailing newline: %q", out)
		}
	})

	t.Run("into an empty file", func(t *testing.T) {
		out := apply(t, p, "", Ops{Creates: []Create{{Text: "first"}}})
		if out != "- [ ] first\n" {
			t.Errorf("got %q", out)
		}
	})

	t.Run("with an explicit status", func(t *testing.T) {
		out := apply(t, p, "- [ ] a\n", Ops{Creates: []Create{{Text: "b", Status: StatusReview}}})
		if out != "- [>] b\n- [ ] a\n" {
			t.Errorf("got %q", out)
		}
	})

	t.Run("keeps prose after the list", func(t *testing.T) {
		md := "- [ ] a\n\ntrailing prose\n"
		out := apply(t, p, md, Ops{Creates: []Create{{Text: "b"}}})
		want := "- [ ] b\n- [ ] a\n\ntrailing prose\n"
		if out != want {
			t.Errorf("got %q\nwant %q", out, want)
		}
	})

	t.Run("creates more than one ticket at the head, in order", func(t *testing.T) {
		md := "- [ ] a\n- [ ] b\n"
		out := apply(t, p, md, Ops{Creates: []Create{{Text: "one"}, {Text: "two"}}})
		if out != "- [ ] one\n- [ ] two\n- [ ] a\n- [ ] b\n" {
			t.Errorf("got %q", out)
		}
	})

	// A create anchors on the first *surviving* task, so deleting the current
	// head in the same batch cannot make both edits fight over byte 0.
	t.Run("create alongside deleting the current first ticket", func(t *testing.T) {
		md := "- [ ] going away\n- [ ] stay\n"
		items := parse(t, p, md)
		out := apply(t, p, md, Ops{
			Deletes: []string{items[0].ID},
			Creates: []Create{{Text: "new head"}},
		})
		if out != "- [ ] new head\n- [ ] stay\n" {
			t.Errorf("got %q", out)
		}
	})
}

// A delete removes the whole item — first line plus continuation and nested
// lines — and leaves the lines around it byte-for-byte intact.
func TestApplyDelete(t *testing.T) {
	p := newTestParser(t)

	t.Run("single line", func(t *testing.T) {
		md := "- [ ] keep me\n- [x] remove me\n- [/] keep me too\n"
		items := parse(t, p, md)
		out := apply(t, p, md, Ops{Deletes: []string{items[1].ID}})
		want := "- [ ] keep me\n- [/] keep me too\n"
		if out != want {
			t.Errorf("got %q\nwant %q", out, want)
		}
	})

	t.Run("item with continuation lines", func(t *testing.T) {
		md := "- [ ] parent\n- [/] nested\n  continuation here\n    deeper line\n- [x] last\n"
		items := parse(t, p, md)
		if len(items) != 3 {
			t.Fatalf("got %d items: %+v", len(items), items)
		}
		out := apply(t, p, md, Ops{Deletes: []string{items[1].ID}})
		want := "- [ ] parent\n- [x] last\n"
		if out != want {
			t.Errorf("got %q\nwant %q", out, want)
		}
	})

	t.Run("surrounding blank lines survive", func(t *testing.T) {
		md := "# head\n\n- [ ] one\n\n- [x] two\n\n## tail\n"
		items := parse(t, p, md)
		out := apply(t, p, md, Ops{Deletes: []string{items[0].ID}})
		want := "# head\n\n\n- [x] two\n\n## tail\n"
		if out != want {
			t.Errorf("got %q\nwant %q", out, want)
		}
	})

	t.Run("last ticket of the file", func(t *testing.T) {
		md := "- [ ] first\n- [x] second\n"
		items := parse(t, p, md)
		out := apply(t, p, md, Ops{Deletes: []string{items[1].ID}})
		if out != "- [ ] first\n" {
			t.Errorf("got %q", out)
		}
	})
}

// Mixed batches: several tickets, several kinds of change, applied back to
// front so no offset shifts under another edit.
func TestApplyMixedBatch(t *testing.T) {
	p := newTestParser(t)
	md := "- [ ] alpha\n- [/] beta\n- [x] gamma\n"
	items := parse(t, p, md)
	out := apply(t, p, md, Ops{
		Updates: []Update{
			{ID: items[0].ID, Status: stat(StatusDone)},
			{ID: items[2].ID, Text: str("renamed")},
		},
		Deletes: []string{items[1].ID},
		Creates: []Create{{Text: "delta"}},
	})
	want := "- [ ] delta\n- [x] alpha\n- [x] renamed\n"
	if out != want {
		t.Errorf("got %q\nwant %q", out, want)
	}
}

// Everything the plan calls "byte-for-byte untouched": prose, headings, code
// fences, CRLF endings and a BOM must survive a save.
func TestApplyPreservesUnrelatedBytes(t *testing.T) {
	p := newTestParser(t)
	md := "\uFEFF# Title\r\n\r\nSome prose with  trailing spaces.  \r\n\r\n" +
		"```js\r\n// - [ ] not a task\r\n```\r\n\r\n- [ ] real task\r\n\r\nThe end.\r\n"
	items := parse(t, p, md)
	if len(items) != 1 {
		t.Fatalf("got %d items: %+v", len(items), items)
	}

	out, err := Apply([]byte(md), items, Ops{
		Updates: []Update{{ID: items[0].ID, Status: stat(StatusDoing)}},
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "\uFEFF# Title\r\n") {
		t.Error("BOM or CRLF on the heading was rewritten")
	}
	if !strings.Contains(got, "Some prose with  trailing spaces.  \r\n") {
		t.Error("prose bytes were rewritten")
	}
	if !strings.Contains(got, "// - [ ] not a task\r\n") {
		t.Error("the code fence was rewritten")
	}
	if !strings.Contains(got, "- [/] real task\r\n") {
		t.Errorf("status was not flipped: %q", got)
	}
	if !strings.HasSuffix(got, "The end.\r\n") {
		t.Error("the tail was rewritten")
	}
	// Only one byte changed.
	if len(got) != len(md) {
		t.Errorf("length changed: %d -> %d", len(md), len(got))
	}
}

// The batch must fail loudly rather than write a file it half understood.
func TestApplyRejectsBadBatches(t *testing.T) {
	p := newTestParser(t)
	md := "- [ ] one\n- [x] two\n"
	items := parse(t, p, md)

	cases := []struct {
		name string
		ops  Ops
		want string
	}{
		{"unknown update id", Ops{Updates: []Update{{ID: "999-ffff", Status: stat(StatusDone)}}}, "unknown ticket"},
		{"unknown delete id", Ops{Deletes: []string{"999-ffff"}}, "unknown ticket"},
		{"unknown create status", Ops{Creates: []Create{{Text: "x", Status: Status("bogus")}}}, "unknown status"},
		{"unknown update status", Ops{Updates: []Update{{ID: items[0].ID, Status: stat(Status("bogus"))}}}, "unknown status"},
		{"multi-line text", Ops{Updates: []Update{{ID: items[0].ID, Text: str("two\nlines")}}}, "single line"},
		{"multi-line create", Ops{Creates: []Create{{Text: "two\nlines"}}}, "single line"},
		{"update and delete the same ticket", Ops{
			Updates: []Update{{ID: items[0].ID, Status: stat(StatusDone)}},
			Deletes: []string{items[0].ID},
		}, "updated and deleted"},
		{"oversize text", Ops{Updates: []Update{
			{ID: items[0].ID, Text: str(strings.Repeat("x", maxTicketBytes+1))},
		}}, "over"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Apply([]byte(md), items, tc.ops)
			if err == nil {
				t.Fatalf("Apply accepted the batch and produced %q", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %q, want it to contain %q", err, tc.want)
			}
			if out != nil {
				t.Errorf("a rejected batch returned bytes: %q", out)
			}
		})
	}
}

// An empty batch is a no-op, not a rewrite.
func TestApplyEmptyBatch(t *testing.T) {
	p := newTestParser(t)
	md := "- [ ] one\n"
	items := parse(t, p, md)
	out, err := Apply([]byte(md), items, Ops{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if string(out) != md {
		t.Errorf("empty batch rewrote the file: %q", out)
	}
}

// Overlapping ranges are a bug in the span maths, so applyReplacements must
// refuse them instead of silently producing a mangled file.
func TestApplyReplacementsRejectsOverlap(t *testing.T) {
	md := "abcdefgh"
	_, err := applyReplacements([]byte(md), []replacement{
		{start: 1, end: 5, with: []byte("X")},
		{start: 4, end: 6, with: []byte("Y")},
	})
	if err == nil || !strings.Contains(err.Error(), "overlapping") {
		t.Errorf("err = %v, want an overlap error", err)
	}
	if _, err := applyReplacements([]byte(md), []replacement{{start: 7, end: 99}}); err == nil {
		t.Error("an out of range edit was accepted")
	}
}

// New tickets anchor on the head of the list: the first task the batch does
// not delete, which is also what keeps a create from colliding with a delete of
// that same ticket.
func TestInsertTarget(t *testing.T) {
	p := newTestParser(t)

	items := parse(t, p, "- [ ] a\n  - [/] nested\n")
	at, prefix, bullet := insertTarget(items, nil)
	if at != 0 || prefix != "" || bullet != "-" {
		t.Errorf("head of a flat list: at=%d prefix=%q bullet=%q", at, prefix, bullet)
	}

	indented := parse(t, p, "- first\n  - [/] nested\n")
	at, prefix, bullet = insertTarget(indented, nil)
	if prefix != "  " || bullet != "-" {
		t.Errorf("joined the indented list: prefix=%q bullet=%q", prefix, bullet)
	}
	if at != len("- first\n") {
		t.Errorf("at=%d, want the start of the indented task", at)
	}

	// Deleting the head of a flat list moves the anchor to the next surviving
	// task — which is indented, so the new ticket joins that list.
	two := parse(t, p, "- [ ] a\n  - [/] nested\n")
	at, prefix, bullet = insertTarget(two, map[string]bool{two[0].ID: true})
	if at != len("- [ ] a\n") || prefix != "  " || bullet != "-" {
		t.Errorf("head deleted: at=%d prefix=%q bullet=%q", at, prefix, bullet)
	}

	// Every task deleted leaves nothing to anchor on.
	at, _, _ = insertTarget(indented, map[string]bool{indented[0].ID: true})
	if at != -1 {
		t.Errorf("no survivor: at=%d, want -1", at)
	}

	at, prefix, bullet = insertTarget(nil, nil)
	if at != -1 || prefix != "" || bullet != "-" {
		t.Errorf("empty board: at=%d prefix=%q bullet=%q", at, prefix, bullet)
	}
}
