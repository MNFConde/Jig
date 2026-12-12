package tui

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"jig/core"
	"jig/session"
)

func (m *model) allowWrite(operation string) bool {
	switch {
	case m.state.ID == "" || m.inFlight:
		return false
	case m.requireRefresh:
		m.status = "尚未核对写入结果，请用 /status 重新查询"
	case m.state.Status == "completed":
		m.status = "会话已完成，请新建会话"
	case operation == "retry" || operation == "confirm":
		if (m.state.Status == "failed" || m.state.Status == "pending_confirmation") && hasRecovery(m.diagnosis.Recovery, operation) {
			return true
		}
		m.status = "当前没有此恢复操作，请用 /failure 查看诊断"
	case m.state.Status == "failed" || m.state.Status == "pending_confirmation":
		m.status = "请用 /failure 查看当前恢复操作"
	default:
		return true
	}
	return false
}

// Writes outlive view changes. Keep their owners until the corresponding
// response arrives, even if the user opens another session and comes back.
func (m *model) startWrite() uint64 {
	if m.pendingWrites == nil {
		m.pendingWrites = make(map[string]uint64)
	}
	m.writeRequest++
	m.pendingWrites[m.state.ID] = m.writeRequest
	m.inFlight = true
	return m.writeRequest
}

func unknownWriteResult(err error) bool {
	if api, ok := errors.AsType[*httpAPIError](err); ok {
		return api.Status >= http.StatusInternalServerError || api.Status == http.StatusRequestTimeout || api.Code == "internal_error"
	}
	return !errors.Is(err, session.ErrConflict) && !errors.Is(err, session.ErrInvalid) &&
		!errors.Is(err, session.ErrPending) && !errors.Is(err, session.ErrNotFound) &&
		!errors.Is(err, session.ErrClarificationRequired) &&
		!errors.Is(err, core.ErrExecutionFailed) && !errors.Is(err, core.ErrInvalidPlan)
}

func (m *model) finishWrite(msg actionMsg) tea.Cmd {
	owner, ok := m.pendingWrites[msg.sessionID]
	if !ok || owner != msg.request {
		return nil
	}
	delete(m.pendingWrites, msg.sessionID)
	if m.loading {
		if msg.sessionID == m.loadingSession {
			m.writeFinishedDuringLoad = true
		}
		return nil
	}
	if msg.sessionID != m.state.ID {
		return nil
	}
	m.inFlight = false
	m.writeEpoch++
	m.diagnosisRequest++
	if msg.generation != m.generation {
		// The reopened view may have loaded before this write committed.
		m.requireRefresh = true
		m.diagnosis = session.Failure{}
		m.status = "先前写请求已返回，正在核对持久状态"
		m.syncViewport()
		return m.refresh()
	}
	m.logOperation(msg.name, msg.err)
	m.acceptState(msg.state)
	if msg.err != nil {
		m.requireRefresh = true
		m.diagnosis = session.Failure{}
		m.status = msg.name + "失败：" + msg.err.Error() + "；正在核对持久状态"
		if unknownWriteResult(msg.err) {
			m.status = msg.name + "结果未知，正在核对持久状态；可用 /status 重查"
		}
		m.log = append(m.log, errorStyle.Render(m.status))
		if m.partialBase == nil {
			m.clearOutput(true)
		}
	} else {
		if !m.requireRefresh && msg.inputKind == "task" && msg.inputRun && msg.state.ID == m.state.ID &&
			msg.state.Revision == m.state.Revision && m.state.Status == "ready" && m.state.Clarification == nil {
			id, revision := msg.state.ID, msg.state.Revision
			return m.perform("推进", func() (session.Session, error) { return m.backend.Advance(m.ctx, id, revision) })
		}
		m.status = fmt.Sprintf("%s完成：%s（revision %d）", msg.name, m.state.Status, m.state.Revision)
		if msg.inputKind == "task" {
			m.status = "已记录任务或回复，输入 /run 或 /continue 推进"
		}
		if m.state.Clarification != nil {
			m.status = "等待澄清，请回复后再推进"
		}
		if m.partialBase == nil {
			m.clearOutput(false)
		}
	}
	m.syncViewport()
	return m.refresh()
}

func (m *model) acceptState(state session.Session) {
	if state.ID == "" || state.ID != m.state.ID || state.Revision < m.state.Revision {
		return
	}
	if state.Revision != m.state.Revision || state.Status != m.state.Status {
		if m.diagnosis.Status != "" {
			m.status = fmt.Sprintf("会话状态：%s（revision %d）", state.Status, state.Revision)
		}
		m.diagnosis = session.Failure{}
		m.diagnosisRequest++
	}
	m.state = state
	if m.partialBase != nil && *m.partialBase < state.Revision {
		m.clearOutput(state.Status == "failed" || state.Status == "pending_confirmation")
		m.status = fmt.Sprintf("会话状态：%s（revision %d）", state.Status, state.Revision)
	}
}

func (m *model) afterRefresh() tea.Cmd {
	if m.requireRefresh {
		m.requireRefresh = false
		m.status = fmt.Sprintf("已核对持久状态：%s（revision %d）", m.state.Status, m.state.Revision)
	}
	if m.state.Status == "failed" || m.state.Status == "pending_confirmation" {
		return m.failure()
	}
	return nil
}

type failureMsg struct {
	failure    session.Failure
	sessionID  string
	generation uint64
	request    uint64
	revision   int64
	err        error
}

func (m *model) failure() tea.Cmd {
	m.diagnosisRequest++
	msg := failureMsg{sessionID: m.state.ID, generation: m.generation, revision: m.state.Revision, request: m.diagnosisRequest}
	return func() tea.Msg {
		msg.failure, msg.err = m.backend.Failure(m.ctx, msg.sessionID)
		return msg
	}
}

func (m *model) finishFailure(msg failureMsg) tea.Cmd {
	if msg.generation != m.generation || msg.sessionID != m.state.ID || msg.revision != m.state.Revision || msg.request != m.diagnosisRequest {
		return nil
	}
	defer m.syncViewport()
	if msg.err != nil {
		m.logOperation("失败查询", msg.err)
		m.diagnosis = session.Failure{}
		m.status = "读取失败诊断出错，请用 /failure 重新查询"
		return nil
	}
	if msg.failure.Revision != m.state.Revision || msg.failure.Status != m.state.Status || (msg.failure.Session.ID != "" && msg.failure.Session.ID != m.state.ID) {
		m.status = "诊断与当前会话不一致，请用 /status 重新核对"
		m.diagnosis = session.Failure{}
		m.requireRefresh = true
		return nil
	}
	m.status = fmt.Sprintf("失败状态 %s（revision %d）；可恢复操作：%s", msg.failure.Status, msg.failure.Revision, strings.Join(msg.failure.Recovery, ", "))
	m.diagnosis = msg.failure
	return nil
}
