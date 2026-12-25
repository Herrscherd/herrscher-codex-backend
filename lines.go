package codex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/Herrscherd/herrscher-backend-kit/child"
)

const maxLineBytes = 16 << 20

var errLineTooLong = errors.New("codex wrote a line longer than the backend reads")

func readLine(reader *bufio.Reader) ([]byte, error) {
	line, err := child.ReadLine(reader, maxLineBytes)
	if errors.Is(err, child.ErrLineTooLong) {
		return nil, fmt.Errorf("%w: no line end within %d bytes", errLineTooLong, maxLineBytes)
	}
	return line, err
}

type execAnswer struct {
	message   string
	plainText string
}

func readExecAnswer(output io.Reader) (string, error) {
	reader := bufio.NewReader(output)
	var answer execAnswer
	for {
		line, err := readLine(reader)
		answer.observe(bytes.TrimSpace(line))
		if errors.Is(err, io.EOF) {
			return answer.text(), nil
		}
		if err != nil {
			return answer.text(), err
		}
	}
}

func (a *execAnswer) observe(line []byte) {
	if len(line) == 0 {
		return
	}
	var event struct {
		Item struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
	}
	decoded := json.Unmarshal(line, &event) == nil
	if decoded && (event.Item.Type == "agentMessage" || event.Item.Type == "agent_message") && event.Item.Text != "" {
		a.message = event.Item.Text
	}
	if line[0] != '{' {
		a.plainText = string(line)
	}
}

func (a *execAnswer) text() string {
	if a.message != "" {
		return a.message
	}
	return a.plainText
}
