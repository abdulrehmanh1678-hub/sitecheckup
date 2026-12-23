package audit

import "time"

// Diff says what changed between two audits of the same site.
type Diff struct {
	Site       string         `json:"site"`
	Before     time.Time      `json:"before"`
	After      time.Time      `json:"after"`
	ScoreFrom  int            `json:"score_from"`
	ScoreTo    int            `json:"score_to"`
	GradeFrom  string         `json:"grade_from"`
	GradeTo    string         `json:"grade_to"`
	Categories []CategoryDiff `json:"categories"`
	Fixed      []Issue        `json:"fixed"`
	New        []Issue        `json:"new"`
	Remaining  []Remaining    `json:"remaining"`
}

// CategoryDiff is one category's score before and after.
type CategoryDiff struct {
	Name Category `json:"name"`
	From int      `json:"from"`
	To   int      `json:"to"`
}

// Remaining is an issue found both times.
type Remaining struct {
	Issue
	Before int `json:"before"` // findings in the first audit
	Now    int `json:"now"`
}

// Compare lists what was fixed, what is new and what is left. An issue counts
// as fixed only when the second audit ran the check and it passed, so turning
// a check off never looks like progress.
func Compare(before, after *Report) *Diff {
	d := &Diff{
		Site: after.Site, Before: before.Generated, After: after.Generated,
		ScoreFrom: before.Score, ScoreTo: after.Score,
		GradeFrom: before.Grade, GradeTo: after.Grade,
		Fixed: []Issue{}, New: []Issue{}, Remaining: []Remaining{},
	}
	old := map[string]Issue{}
	for _, issue := range before.Issues {
		old[issue.ID] = issue
	}
	passed := map[string]bool{}
	for _, p := range after.Passed {
		passed[p.ID] = true
	}
	for _, issue := range before.Issues {
		if passed[issue.ID] {
			d.Fixed = append(d.Fixed, issue)
		}
	}
	for _, issue := range after.Issues {
		if was, ok := old[issue.ID]; ok {
			d.Remaining = append(d.Remaining, Remaining{Issue: issue, Before: len(was.Findings), Now: len(issue.Findings)})
		} else {
			d.New = append(d.New, issue)
		}
	}
	from := map[Category]int{}
	for _, c := range before.Categories {
		from[c.Name] = c.Score
	}
	for _, c := range after.Categories {
		if score, ok := from[c.Name]; ok {
			d.Categories = append(d.Categories, CategoryDiff{c.Name, score, c.Score})
		}
	}
	return d
}
