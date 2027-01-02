package codex

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
)

type rpcRequest struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params"`
}

type rpcNotice struct {
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type noParams struct{}

type clientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

type initializeParams struct {
	ClientInfo   clientInfo `json:"clientInfo"`
	Capabilities *noParams  `json:"capabilities,omitempty"`
}

type threadStartParams struct {
	Model string `json:"model,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
}

type threadParams struct {
	ThreadID string `json:"threadId"`
}

type threadResumeParams struct {
	ThreadID     string `json:"threadId"`
	ExcludeTurns bool   `json:"excludeTurns"`
}

type turnStartParams struct {
	ThreadID string      `json:"threadId"`
	Input    []textInput `json:"input"`
	Model    string      `json:"model,omitempty"`
	Effort   string      `json:"effort,omitempty"`
}

type textInput struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type approvalReply struct {
	ID     requestID        `json:"id"`
	Result approvalDecision `json:"result"`
}

type approvalDecision struct {
	Decision string `json:"decision"`
}

type requestID struct {
	wire      json.RawMessage
	key       string
	number    float64
	isPresent bool
	isNumber  bool
}

func (id requestID) MarshalJSON() ([]byte, error) {
	return id.wire.MarshalJSON()
}

func (id requestID) matches(sent int) bool {
	return id.isNumber && id.number == float64(sent)
}

type serverMessage struct {
	id             requestID
	method         string
	isMethodSet    bool
	params         messageParams
	resultThreadID string
	resultTurnID   string
	result         json.RawMessage
	rejection      *rpcRejection
}

type rpcRejection struct {
	message string
}

func (m serverMessage) answers(sent int) bool {
	return !m.isMethodSet && m.id.matches(sent)
}

func (m serverMessage) refusal() error {
	if m.rejection == nil {
		return nil
	}
	return fmt.Errorf("%w: %s", errCodexRPC, m.rejection.message)
}

func (m serverMessage) isRequest() bool {
	return m.id.isPresent && m.isMethodSet
}

type messageParams struct {
	threadID     string
	turnID       string
	itemID       string
	delta        string
	willRetry    bool
	errorMessage string
	command      string
	changedPaths []string
	turn         turnState
	item         threadItem
}

type turnState struct {
	id           string
	status       string
	errorMessage string
}

type itemKind int

const (
	itemOther itemKind = iota
	itemCommand
	itemAgentMessage
	itemCompaction
	itemFileChange
	itemMCPTool
)

type threadItem struct {
	id           string
	kind         itemKind
	text         string
	command      string
	status       string
	exitCode     int
	changedPaths []string
	server       string
	tool         string
	errorMessage string
}

func parseServerMessage(line []byte) (serverMessage, error) {
	var fields wireObject
	if err := json.Unmarshal(line, &fields); err != nil {
		return serverMessage{}, err
	}
	result := fields.object(fieldResult)
	message := serverMessage{
		id:             fields.requestID(),
		method:         fields.text(fieldMethod),
		isMethodSet:    fields.isSet(fieldMethod),
		params:         parseParams(fields.object(fieldParams)),
		resultThreadID: result.object(fieldThread).text(fieldID),
		resultTurnID:   result.object(fieldTurn).text(fieldID),
		result:         fields[fieldResult],
	}
	if rejection := fields.object(fieldError); rejection != nil {
		message.rejection = &rpcRejection{message: rejection.text(fieldMessage)}
	}
	return message, nil
}

func parseParams(fields wireObject) messageParams {
	params := messageParams{
		threadID:     fields.text(fieldThreadID),
		turnID:       fields.text(fieldTurnID),
		itemID:       fields.text(fieldItemID),
		delta:        fields.text(fieldDelta),
		willRetry:    fields.flag(fieldWillRetry),
		errorMessage: fields.object(fieldError).text(fieldMessage),
		command:      fields.text(fieldCommand),
		changedPaths: mergePaths(slices.Collect(maps.Keys(fields.object(fieldFileChanges))), fields.changedPaths(), nonEmpty(fields.text(fieldGrantRoot))),
		turn:         parseTurn(fields.object(fieldTurn)),
		item:         parseItem(fields.object(fieldItem)),
	}
	if params.turnID == "" {
		params.turnID = params.turn.id
	}
	return params
}

func parseTurn(fields wireObject) turnState {
	return turnState{
		id:           fields.text(fieldID),
		status:       fields.text(fieldStatus),
		errorMessage: fields.object(fieldError).text(fieldMessage),
	}
}

func parseItem(fields wireObject) threadItem {
	return threadItem{
		id:           fields.text(fieldID),
		kind:         parseItemKind(fields.text(fieldType)),
		text:         fields.text(fieldText),
		command:      fields.text(fieldCommand),
		status:       fields.text(fieldStatus),
		exitCode:     fields.exitCode(),
		changedPaths: fields.changedPaths(),
		server:       fields.text(fieldServer),
		tool:         fields.text(fieldTool),
		errorMessage: fields.object(fieldError).text(fieldMessage),
	}
}

func parseItemKind(name string) itemKind {
	switch name {
	case "commandExecution", "command_execution":
		return itemCommand
	case "agentMessage", "agent_message":
		return itemAgentMessage
	case itemContextCompaction:
		return itemCompaction
	case "fileChange":
		return itemFileChange
	case itemMCPToolCall:
		return itemMCPTool
	}
	return itemOther
}

type wireObject map[string]json.RawMessage

func (o wireObject) isSet(key string) bool {
	raw, isPresent := o[key]
	return isPresent && string(raw) != "null"
}

func (o wireObject) text(key string) string {
	return lenient[string](o[key])
}

func (o wireObject) flag(key string) bool {
	return lenient[bool](o[key])
}

func (o wireObject) object(key string) wireObject {
	return lenient[wireObject](o[key])
}

func (o wireObject) changedPaths() []string {
	var paths []string
	for _, change := range lenient[[]wireObject](o[fieldChanges]) {
		paths = append(paths, nonEmpty(change.text(fieldPath), change.object(fieldKind).text(fieldMovePath))...)
	}
	return mergePaths(paths)
}

func mergePaths(groups ...[]string) []string {
	merged := slices.Concat(groups...)
	slices.Sort(merged)
	return slices.Compact(merged)
}

func (o wireObject) exitCode() int {
	code := lenient[float64](o[fieldExitCode])
	if code != math.Trunc(code) || code < math.MinInt32 || code > math.MaxInt32 {
		return 0
	}
	return int(code)
}

func (o wireObject) requestID() requestID {
	raw, isPresent := o[fieldID]
	parsed := requestID{wire: raw, isPresent: isPresent, key: lenient[string](raw)}
	if number := lenient[*float64](raw); number != nil {
		parsed.isNumber = true
		parsed.number = *number
		parsed.key = string(raw)
	}
	return parsed
}

func lenient[Value any](raw json.RawMessage) Value {
	var value Value
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		var absent Value
		return absent
	}
	return value
}
