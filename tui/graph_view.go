package tui

import (
	"encoding/json"
	"fmt"
	"strings"

	"jig/workflow"
)

func (m *model) graphView() string {
	definition := m.definition
	title := "流程（只读）"
	if m.page == pageWorkflow {
		definition = workflow.Definition{}
		title = "活跃工作流流程（只读）"
		if m.activeWorkflowLoaded {
			definition = m.activeWorkflow
		}
	}
	if len(definition.Nodes) == 0 {
		return mutedStyle.Render(fitText("流程图暂不可用", m.width))
	}
	current := ""
	completed := make(map[string]bool)
	if m.page != pageWorkflow {
		for _, event := range m.events {
			if event.NodeID != "" {
				current = event.NodeID
			}
			if event.Type == "step_completed" {
				completed[event.NodeID] = true
			}
		}
		if m.activeNode != "" {
			current = m.activeNode
		}
	}
	nodes := make(map[string]workflow.Node, len(definition.Nodes))
	for _, node := range definition.Nodes {
		nodes[node.ID] = node
	}
	parts := make([]string, 0, len(definition.Edges))
	nodeWidth := 0
	if m.width > 0 {
		nodeWidth = max(3, (m.width-3)/2)
	}
	for _, edge := range definition.Edges {
		from, fromOK := nodes[edge.From]
		to, toOK := nodes[edge.To]
		if !fromOK || !toOK {
			continue
		}
		parts = append(parts, nodeLabel(from, current, completed, nodeWidth)+" → "+nodeLabel(to, current, completed, nodeWidth))
	}
	allRows := append([]string{fitText(title, m.width)}, parts...)
	limit := m.graphRowLimit()
	if len(allRows) <= limit {
		return strings.Join(allRows, "\n")
	}
	hidden := len(allRows) - limit + 1
	if limit <= 1 {
		return fitText(fmt.Sprintf("流程（只读，已截断：隐藏 %d 条边）", len(parts)), m.width)
	}
	visibleEdges := limit - 2
	rows := append([]string(nil), allRows[:1+visibleEdges]...)
	rows = append(rows, fitText(fmt.Sprintf("… 已截断，隐藏 %d 条边", hidden), m.width))
	return strings.Join(rows, "\n")
}

func (m *model) graphRowLimit() int {
	if m.height <= 0 {
		return 1 + len(m.definition.Edges)
	}
	// Leave at least one row for the conversation viewport.
	return max(1, m.height-m.fixedRows()-1)
}

func nodeLabel(node workflow.Node, current string, completed map[string]bool, width int) string {
	label := "· " + node.ID + "(" + node.Kind + ")"
	if node.ID == current {
		label = "▶ " + node.ID + "(" + node.Kind + ")"
		return activeStyle.Render(fitText(label, width))
	}
	if completed[node.ID] {
		label = "✓ " + node.ID + "(" + node.Kind + ")"
	}
	return fitText(label, width)
}

func (m *model) currentStep() (int, int, string) {
	var titles []string
	completed := 0
	for _, event := range m.events {
		if event.Type == "split" {
			var payload struct {
				Plan  []workflow.PlanStep `json:"plan"`
				Steps []string            `json:"steps"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				for _, step := range payload.Plan {
					titles = append(titles, step.Title)
				}
				if len(titles) == 0 {
					titles = append(titles, payload.Steps...)
				}
			}
		}
		if event.Type == "step_completed" && event.Step > completed {
			completed = event.Step
		}
	}
	if len(titles) == 0 {
		titles = append(titles, m.definition.Steps...)
	}
	if len(titles) == 0 {
		return 0, 0, ""
	}
	if m.state.Status == "completed" {
		completed = len(titles)
	}
	step := completed + 1
	if m.activeStep > step && m.activeStep <= len(titles) {
		step = m.activeStep
	}
	if step > len(titles) {
		step = len(titles)
	}
	return step, len(titles), titles[step-1]
}
