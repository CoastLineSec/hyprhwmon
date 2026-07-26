package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestTabNavigationFetchesSmart(t *testing.T) {
	m := &model{tab: 2}
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	if m.tab != 3 {
		t.Fatalf("tab=%d, want Drives tab", m.tab)
	}
	if cmd == nil {
		t.Fatal("entering Drives through Tab did not schedule a SMART fetch")
	}
}

func TestViewHandlesTinyTerminalHeight(t *testing.T) {
	for _, height := range []int{0, 1, 2} {
		t.Run(string(rune('0'+height)), func(t *testing.T) {
			m := &model{width: 40, height: height, sortBy: "cpu"}
			_ = m.View()
		})
	}
}
