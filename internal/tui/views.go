package tui

import (
	"fmt"
	"slices"
	"strings"
)

// detailView renders one observation: its metadata, full content, archived
// versions and relations, plus the delete confirmation when it is pending.
func (m Model) detailView() string {
	d := m.detail
	if d.ID == 0 {
		return dimStyle.Render("nothing selected")
	}
	var b strings.Builder
	pin := "unpinned"
	if d.Pinned {
		pin = "pinned"
	}
	b.WriteString(titleStyle.Render(d.Title) + "\n")
	b.WriteString(dimStyle.Render(fmt.Sprintf("%s  %s  project %s  scope %s  %s", d.Type, d.State, d.Project, d.Scope, pin)) + "\n")
	b.WriteString(dimStyle.Render("updated "+d.UpdatedAt) + "\n\n")
	b.WriteString(d.Content)
	if len(d.Versions) > 0 {
		b.WriteString("\n\n" + dimStyle.Render(fmt.Sprintf("versions (%d)", len(d.Versions))) + "\n")
		for _, v := range d.Versions {
			b.WriteString(fmt.Sprintf("  v%d  %s  %s\n", v.Version, v.Title, dimStyle.Render(v.CreatedAt)))
		}
	}
	if len(d.Relations) > 0 {
		b.WriteString("\n\n" + dimStyle.Render("relations") + "\n")
		for _, r := range d.Relations {
			b.WriteString(fmt.Sprintf("  %s %d\n", r.Relation, r.TargetID))
		}
	}
	if m.pendingDeleteID != 0 {
		b.WriteString("\n\n" + errorStyle.Render("delete this observation? y/n"))
	}
	return b.String()
}

// timelineView renders the observations saved in the same session as the
// selected one, oldest first.
func (m Model) timelineView() string {
	if len(m.timeline) == 0 {
		return dimStyle.Render("no timeline entries")
	}
	var b strings.Builder
	b.WriteString(dimStyle.Render("session timeline") + "\n\n")
	for _, h := range m.timeline {
		marker := "  "
		line := fmt.Sprintf("%s  %s", h.Type, h.Title)
		if h.ID == m.detail.ID {
			marker = "> "
			line = selectedStyle.Render(line)
		}
		b.WriteString(marker + line + "\n")
	}
	return b.String()
}

// statsView renders the store's aggregate counts.
func (m Model) statsView() string {
	st := m.stats
	var b strings.Builder
	b.WriteString(fmt.Sprintf("live %d  pinned %d  needs review %d  deleted %d\n", st.Live, st.Pinned, st.NeedsReview, st.Deleted))
	b.WriteString("\n" + dimStyle.Render("by type") + "\n")
	for _, typ := range sortedKeys(st.ByType) {
		b.WriteString(fmt.Sprintf("  %-12s %d\n", typ, st.ByType[typ]))
	}
	b.WriteString("\n" + dimStyle.Render("projects") + "\n")
	for _, p := range st.Projects {
		b.WriteString(fmt.Sprintf("  %-12s %d\n", p.Project, p.Count))
	}
	return b.String()
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
