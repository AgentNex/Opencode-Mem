// Package tui is the interactive terminal interface for browsing memory:
// search, recent observations, a detail view and stats.
package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// view is the screen currently shown.
type view int

const (
	viewSearch view = iota
	viewRecent
	viewDetail
	viewStats
	// viewTimeline is not a tab: it is reached from detail with t and returns
	// there with esc.
	viewTimeline
)

// viewOrder is the tab order and each view's label.
var viewOrder = []struct {
	v    view
	name string
}{
	{viewSearch, "search"},
	{viewRecent, "recent"},
	{viewDetail, "detail"},
	{viewStats, "stats"},
}

var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	dimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	errorStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	selectedStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("14"))
)

// Model is the TUI state. It implements tea.Model.
type Model struct {
	store   *store.Store
	project string
	ctx     context.Context

	view  view
	back  view // the view esc returns to from detail
	query string
	focus bool

	hits   []store.SearchHit
	cursor int

	detail   store.ObservationDetail
	timeline []store.SearchHit
	stats    store.Stats

	// pendingDeleteID is the observation the user confirmed with d; while it
	// is non-zero only y, n, esc and q are accepted, so navigation cannot move
	// the target out from under the confirmation.
	pendingDeleteID   int64
	pendingDeleteBack view
	err               error
}

// New builds the TUI model, starting on the recent view, and loads its first
// page of observations.
func New(st *store.Store, project string) Model {
	m := Model{store: st, project: project, ctx: context.Background(), view: viewRecent}
	m.refresh()
	return m
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// ctrl+c quits from every view, whether or not the search input has focus.
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}

	if m.focus {
		switch msg.Type {
		case tea.KeyEsc:
			m.focus = false
			m.query = ""
			m.view = viewRecent
			m.refresh()
		case tea.KeyEnter:
			m.focus = false
		case tea.KeyBackspace:
			if r := []rune(m.query); len(r) > 0 {
				m.query = string(r[:len(r)-1])
				m.refresh()
			}
		case tea.KeyRunes:
			m.query += string(msg.Runes)
			m.refresh()
		case tea.KeySpace:
			// Space may arrive with empty Runes, so append it literally.
			m.query += " "
			m.refresh()
		}
		return m, nil
	}

	// While a delete is pending only the answer keys are accepted: navigation
	// must not change which observation the confirmation refers to.
	if m.pendingDeleteID != 0 {
		switch msg.String() {
		case "y":
			id, back := m.pendingDeleteID, m.pendingDeleteBack
			m.pendingDeleteID = 0
			if err := m.store.DeleteObservation(m.ctx, id, false); err != nil {
				m.err = err
			} else {
				m.view = back
				m.refresh()
			}
		case "n", "esc":
			m.pendingDeleteID = 0
		case "q":
			return m, tea.Quit
		}
		return m, nil
	}

	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "/":
		m.view = viewSearch
		m.focus = true
	case "esc":
		switch m.view {
		case viewDetail:
			m.view = m.back
		case viewTimeline:
			m.view = viewDetail
		default:
			m.query = ""
		}
		m.refresh()
	case "r":
		m.view = viewRecent
		m.query = ""
		m.refresh()
	case "t":
		switch m.view {
		case viewDetail:
			m.view = viewTimeline
		case viewTimeline:
			m.view = viewDetail
		default:
			m.view = viewStats
		}
		m.refresh()
	case "p":
		if m.view == viewDetail && m.detail.ID != 0 {
			// Only refresh on success: refresh clears m.err, which would hide
			// a failed pin write.
			if err := m.store.SetPinned(m.ctx, m.detail.ID, !m.detail.Pinned); err != nil {
				m.err = err
			} else {
				m.refresh()
			}
		}
	case "d":
		if m.view == viewDetail && m.detail.ID != 0 {
			m.pendingDeleteID = m.detail.ID
			m.pendingDeleteBack = m.back
		}
	case "j", "down":
		if m.cursor < len(m.hits)-1 {
			m.cursor++
			if m.view == viewDetail {
				m.refresh()
			}
		}
	case "k", "up":
		if m.cursor > 0 {
			m.cursor--
			if m.view == viewDetail {
				m.refresh()
			}
		}
	case "enter":
		if (m.view == viewSearch || m.view == viewRecent) && len(m.hits) > 0 {
			m.back = m.view
			m.view = viewDetail
			m.refresh()
		}
	}
	return m, nil
}

// refresh reloads the data behind the current view from the store.
func (m *Model) refresh() {
	m.err = nil
	switch m.view {
	case viewSearch, viewRecent:
		q := store.SearchQuery{Project: m.project, Limit: 50}
		if m.view == viewSearch {
			q.Text = m.query
		}
		hits, _, err := m.store.SearchObservations(m.ctx, q)
		if err != nil {
			m.err = err
			m.hits = nil
			return
		}
		m.hits = hits
		if m.cursor >= len(m.hits) {
			m.cursor = len(m.hits) - 1
		}
		if m.cursor < 0 {
			m.cursor = 0
		}
	case viewDetail:
		if len(m.hits) == 0 {
			return
		}
		d, err := m.store.GetObservation(m.ctx, m.hits[m.cursor].ID)
		if err != nil {
			m.err = err
			return
		}
		m.detail = d
	case viewTimeline:
		if m.detail.ID == 0 {
			return
		}
		hits, err := m.store.Timeline(m.ctx, m.detail.ID)
		if err != nil {
			m.err = err
			return
		}
		m.timeline = hits
	case viewStats:
		st, err := m.store.Stats(m.ctx, m.project)
		if err != nil {
			m.err = err
			return
		}
		m.stats = st
	}
}

// View implements tea.Model.
func (m Model) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("opencode-mem"))
	if m.project != "" {
		b.WriteString(dimStyle.Render("  " + m.project))
	}
	b.WriteString("\n")
	b.WriteString(m.tabs())
	b.WriteString("\n\n")

	if m.err != nil {
		b.WriteString(errorStyle.Render("error: " + m.err.Error()))
		b.WriteString("\n\n")
	}

	switch m.view {
	case viewDetail:
		b.WriteString(m.detailView())
	case viewTimeline:
		b.WriteString(m.timelineView())
	case viewStats:
		b.WriteString(m.statsView())
	default:
		b.WriteString(m.listView())
	}

	b.WriteString("\n")
	b.WriteString(dimStyle.Render(m.help()))
	return b.String()
}

func (m Model) tabs() string {
	parts := make([]string, 0, len(viewOrder))
	for _, v := range viewOrder {
		if v.v == m.view || (v.v == viewDetail && m.view == viewTimeline) {
			parts = append(parts, titleStyle.Render("["+v.name+"]"))
		} else {
			parts = append(parts, dimStyle.Render(" "+v.name+" "))
		}
	}
	return strings.Join(parts, " ")
}

func (m Model) help() string {
	if m.focus {
		return "esc: leave search  ctrl+c: quit"
	}
	if m.pendingDeleteID != 0 {
		return "y: delete  n: cancel"
	}
	switch m.view {
	case viewDetail:
		return "p: pin  t: timeline  d: delete  j/k: move  esc: back  q: quit"
	case viewTimeline:
		return "t: toggle timeline  esc: back  q: quit"
	}
	return "/: search  r: recent  t: stats  enter: open  j/k: move  esc: back  q: quit"
}

func (m Model) listView() string {
	var b strings.Builder
	if m.focus {
		b.WriteString(titleStyle.Render("/ ") + m.query + titleStyle.Render("_"))
	} else if m.view == viewSearch {
		b.WriteString(dimStyle.Render("search: ") + m.query)
	} else {
		b.WriteString(dimStyle.Render("press / to search"))
	}
	b.WriteString("\n\n")

	if len(m.hits) == 0 {
		b.WriteString(dimStyle.Render("no observations"))
		return b.String()
	}
	for i, h := range m.hits {
		marker := "  "
		line := fmt.Sprintf("%s  %s  %s", h.Type, h.Title, dimStyle.Render(h.Project))
		if i == m.cursor {
			marker = "> "
			line = selectedStyle.Render(h.Type + "  " + h.Title)
			if h.Project != "" {
				line += "  " + dimStyle.Render(h.Project)
			}
		}
		b.WriteString(marker + line + "\n")
	}
	return b.String()
}

// Run starts the interactive program in the alternate screen.
func Run(st *store.Store, project string) error {
	p := tea.NewProgram(New(st, project), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("run tui: %w", err)
	}
	return nil
}
