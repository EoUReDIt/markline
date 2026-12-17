package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/EoUReDIt/markline/internal/cache"
	"github.com/EoUReDIt/markline/internal/ledger"
)

// cmdSearch finds changes through the local SQLite cache. It only reads,
// so it works while Markline is turned off.
func cmdSearch(l *ledger.Ledger, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var q cache.Query
	fs.StringVar(&q.File, "file", "", "")
	fs.StringVar(&q.Status, "status", "", "")
	fs.StringVar(&q.Actor, "actor", "", "")
	fs.StringVar(&q.Since, "since", "", "")
	fs.IntVar(&q.Limit, "limit", 20, "")
	asJSON := fs.Bool("json", false, "")
	words, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	q.Text = strings.Join(words, " ")
	if q.Text == "" && q.File == "" && q.Status == "" && q.Actor == "" && q.Since == "" {
		return errors.New("tell me what to look for, for example `markline search login` or `markline search --file src/auth`")
	}
	c, err := cache.Open(l)
	if err != nil {
		return err
	}
	defer c.Close()
	results, err := c.Search(q)
	if err != nil {
		return err
	}
	if *asJSON {
		if results == nil {
			results = []cache.Result{}
		}
		return writeJSON(out, results)
	}
	if len(results) == 0 {
		fmt.Fprintln(out, "No changes match.")
		return nil
	}
	for _, r := range results {
		fmt.Fprintf(out, "%s  %-10s %s  (%s, %s)\n", r.ID, r.Status, r.Title, r.Actor, shortDay(r.Updated))
		if r.Snippet != "" {
			fmt.Fprintf(out, "    %s\n", r.Snippet)
		}
		if len(r.Matched) > 0 {
			fmt.Fprintf(out, "    files: %s\n", strings.Join(r.Matched, ", "))
		}
	}
	if len(results) == q.Limit {
		fmt.Fprintf(out, "Showing the first %d. Add --limit to see more.\n", q.Limit)
	}
	return nil
}

func shortDay(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ts
}

// parseInterspersed lets flags come before or after the search words.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var words []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return words, nil
		}
		words = append(words, rest[0])
		args = rest[1:]
	}
}

func cmdCache(l *ledger.Ledger, args []string, out io.Writer) error {
	asJSON := false
	sub := "status"
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "status", "rebuild", "clear":
			sub = a
		default:
			return fmt.Errorf("unknown cache command %q (use status, rebuild or clear)", a)
		}
	}
	switch sub {
	case "clear":
		path, err := cache.Clear(l)
		if err != nil {
			return err
		}
		if asJSON {
			return writeJSON(out, map[string]any{"cleared": path})
		}
		fmt.Fprintf(out, "Deleted the search cache (%s). It builds itself again on the next search.\n", path)
		return nil
	case "rebuild":
		if _, err := cache.Clear(l); err != nil {
			return err
		}
	}
	c, err := cache.Open(l)
	if err != nil {
		return err
	}
	defer c.Close()
	st, err := c.Stats()
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(out, st)
	}
	if sub == "rebuild" {
		fmt.Fprintln(out, "Rebuilt the search cache from the files in .changes.")
	}
	fmt.Fprintf(out, "Search cache: %s (%.1f KB, SQLite %s)\n", st.Path, float64(st.SizeBytes)/1024, st.SQLite)
	var parts []string
	for _, s := range []string{ledger.StatusActive, ledger.StatusVerified, ledger.StatusSubmitted, ledger.StatusLanded, ledger.StatusAbandoned} {
		if n := st.ByStatus[s]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, s))
		}
	}
	fmt.Fprintf(out, "Changes: %d", st.Entries)
	if len(parts) > 0 {
		fmt.Fprintf(out, " (%s)", strings.Join(parts, ", "))
	}
	fmt.Fprintf(out, "\nFiles tracked: %d\nEvents: %d\nLast refreshed: %s\n", st.Files, st.Events, st.Refreshed)
	if len(st.Unreadable) > 0 {
		fmt.Fprintf(out, "Left out because they couldn't be read: %s (run `markline doctor`)\n", strings.Join(st.Unreadable, ", "))
	}
	fmt.Fprintln(out, "The cache only holds copies. The Markdown files are what counts, and it is safe to delete.")
	return nil
}
