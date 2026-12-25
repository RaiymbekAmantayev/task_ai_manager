package specifications

import "strings"

// DiffLine is one line of a line-based diff.
type DiffLine struct {
	Op   string `json:"op"` // "=", "+", "-"
	Text string `json:"text"`
}

// SectionDiff describes how a section changed between two versions.
type SectionDiff struct {
	Key    string     `json:"key"`
	Title  string     `json:"title"`
	Change string     `json:"change"` // ADDED, REMOVED, CHANGED, UNCHANGED
	Lines  []DiffLine `json:"lines,omitempty"`
}

// lineDiff computes an LCS-based line diff. Inputs are bounded (sections are limited in size).
func lineDiff(a, b string) []DiffLine {
	al, bl := splitLines(a), splitLines(b)
	n, m := len(al), len(bl)
	if n*m > 4_000_000 { // pathological size: fall back to replace-all
		out := make([]DiffLine, 0, n+m)
		for _, l := range al {
			out = append(out, DiffLine{"-", l})
		}
		for _, l := range bl {
			out = append(out, DiffLine{"+", l})
		}
		return out
	}
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if al[i] == bl[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var out []DiffLine
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case al[i] == bl[j]:
			out = append(out, DiffLine{"=", al[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			out = append(out, DiffLine{"-", al[i]})
			i++
		default:
			out = append(out, DiffLine{"+", bl[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, DiffLine{"-", al[i]})
	}
	for ; j < m; j++ {
		out = append(out, DiffLine{"+", bl[j]})
	}
	return out
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// DiffSections compares two ordered section lists.
func DiffSections(from, to []Section) []SectionDiff {
	fm := map[string]Section{}
	for _, s := range from {
		fm[s.Key] = s
	}
	seen := map[string]bool{}
	var out []SectionDiff
	for _, t := range to {
		seen[t.Key] = true
		f, ok := fm[t.Key]
		switch {
		case !ok:
			out = append(out, SectionDiff{Key: t.Key, Title: t.Title, Change: "ADDED", Lines: lineDiff("", t.Content)})
		case f.Content != t.Content || f.Title != t.Title:
			out = append(out, SectionDiff{Key: t.Key, Title: t.Title, Change: "CHANGED", Lines: lineDiff(f.Content, t.Content)})
		default:
			out = append(out, SectionDiff{Key: t.Key, Title: t.Title, Change: "UNCHANGED"})
		}
	}
	for _, f := range from {
		if !seen[f.Key] {
			out = append(out, SectionDiff{Key: f.Key, Title: f.Title, Change: "REMOVED", Lines: lineDiff(f.Content, "")})
		}
	}
	return out
}
