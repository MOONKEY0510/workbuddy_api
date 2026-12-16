package session

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

type conversationMessage struct {
	Role      string            `json:"role"`
	Content   json.RawMessage   `json:"content"`
	ToolCalls []json.RawMessage `json:"tool_calls"`
}

// ParseConversation derives stable content fingerprints for clients that do
// not send a conversation ID. Tool argument formatting is intentionally not
// part of the fingerprint because clients often reserialize it per turn.
func ParseConversation(body []byte) Conversation {
	if len(body) == 0 {
		return Conversation{}
	}
	var obj struct {
		Messages []conversationMessage `json:"messages"`
	}
	if json.Unmarshal(body, &obj) != nil {
		return Conversation{}
	}
	c := Conversation{Messages: len(obj.Messages)}
	system, firstUser, reply := "", "", ""
	for _, m := range obj.Messages {
		switch m.Role {
		case "system", "developer":
			if system == "" {
				system = rawMessageText(m.Content)
			}
		case "user":
			if firstUser == "" {
				firstUser = messageSignature(m.Content)
			}
		case "assistant":
			if firstUser != "" && reply == "" {
				reply = assistantSignature(m)
			}
		}
		if reply != "" {
			break
		}
	}
	if firstUser == "" {
		return c
	}
	sum := sha256.Sum256([]byte(system + "\x00" + firstUser))
	c.Opener = hex.EncodeToString(sum[:16])
	if reply != "" {
		sum = sha256.Sum256([]byte(system + "\x00" + firstUser + "\x00" + reply))
		c.Seed = hex.EncodeToString(sum[:16])
	}
	return c
}

func rawMessageText(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if s[0] == '"' {
		var text string
		_ = json.Unmarshal(raw, &text)
		return text
	}
	if s[0] != '[' {
		return ""
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

func messageSignature(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if s[0] == '"' {
		return rawMessageText(raw)
	}
	if s[0] != '[' {
		return ""
	}
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var b strings.Builder
	nonText := false
	for _, partRaw := range parts {
		var part struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(partRaw, &part) != nil {
			return ""
		}
		if part.Type == "" || part.Type == "text" {
			b.WriteString(part.Text)
			continue
		}
		nonText = true
		sum := sha256.Sum256(partRaw)
		b.WriteString("\n[" + part.Type + ":" + hex.EncodeToString(sum[:4]) + "]\n")
	}
	if nonText {
		return strings.TrimSpace(b.String())
	}
	return b.String()
}

func assistantSignature(m conversationMessage) string {
	var b strings.Builder
	b.WriteString(rawMessageText(m.Content))
	for _, raw := range m.ToolCalls {
		var call struct {
			ID       string `json:"id"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		if json.Unmarshal(raw, &call) == nil {
			b.WriteString("\x00" + call.ID + "\x00" + call.Function.Name)
		}
	}
	if strings.Trim(b.String(), "\x00") == "" {
		return ""
	}
	return b.String()
}
