package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/xianhua347/slop-ai-gateway/gateway"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

type mcp struct {
	url, session, version string
	http                  *http.Client
	seq                   atomic.Uint64
}
type rpcReply struct {
	ID     uint64              `json:"id"`
	Result json.RawMessage     `json:"result"`
	Error  *struct{ Code int } `json:"error"`
}

func (m *mcp) rpc(ctx context.Context, method string, params any, notify bool, out any) error {
	id := m.seq.Add(1)
	v := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	if !notify {
		v["id"] = id
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", m.url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if m.session != "" {
		req.Header.Set("Mcp-Session-Id", m.session)
	}
	if m.version != "" {
		req.Header.Set("MCP-Protocol-Version", m.version)
	}
	res, err := m.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("MCP HTTP %d", res.StatusCode)
	}
	if method == "initialize" {
		m.session = res.Header.Get("Mcp-Session-Id")
	}
	if notify {
		return nil
	}
	var reply rpcReply
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		s := bufio.NewScanner(io.LimitReader(res.Body, 8<<20))
		s.Buffer(make([]byte, 4096), 4<<20)
		var lines []string
		for s.Scan() {
			line := s.Text()
			if strings.HasPrefix(line, "data:") {
				lines = append(lines, strings.TrimSpace(line[5:]))
			}
			if line == "" && len(lines) > 0 {
				reply = rpcReply{}
				if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &reply); err != nil {
					return err
				}
				lines = nil
				if reply.ID == id {
					break
				}
			}
		}
		if err := s.Err(); err != nil {
			return err
		}
	} else if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&reply); err != nil {
		return err
	}
	if reply.ID != id {
		return errors.New("MCP response ID mismatch")
	}
	if reply.Error != nil {
		return fmt.Errorf("MCP error %d", reply.Error.Code)
	}
	return json.Unmarshal(reply.Result, out)
}

// MCPTools discovers tools on a trusted Streamable HTTP server. A custom client may supply authentication.
func MCPTools(ctx context.Context, endpoint string, client *http.Client) ([]gateway.Tool, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	m := &mcp{url: endpoint, http: client}
	var init struct{ ProtocolVersion string }
	if err := m.rpc(ctx, "initialize", map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "slop-ai-gateway", "version": "0.1"}}, false, &init); err != nil {
		return nil, err
	}
	if init.ProtocolVersion != "2025-03-26" && init.ProtocolVersion != "2025-06-18" {
		return nil, errors.New("unsupported MCP version")
	}
	m.version = init.ProtocolVersion
	if err := m.rpc(ctx, "notifications/initialized", map[string]any{}, true, nil); err != nil {
		return nil, err
	}
	var tools []gateway.Tool
	params := map[string]any{}
	seen := map[string]bool{}
	for {
		var page struct {
			Tools []struct {
				Name, Description string
				InputSchema       map[string]any
			}
			NextCursor string
		}
		if err := m.rpc(ctx, "tools/list", params, false, &page); err != nil {
			return nil, err
		}
		for _, d := range page.Tools {
			tools = append(tools, gateway.Tool{Name: d.Name, Description: d.Description, Parameters: d.InputSchema, Run: func(ctx context.Context, args json.RawMessage) (any, error) {
				var result map[string]any
				err := m.rpc(ctx, "tools/call", map[string]any{"name": d.Name, "arguments": args}, false, &result)
				if result["isError"] == true && err == nil {
					err = errors.New("MCP tool failed")
				}
				return result, err
			}})
		}
		if page.NextCursor == "" {
			return tools, nil
		}
		if seen[page.NextCursor] {
			return nil, errors.New("repeated MCP cursor")
		}
		seen[page.NextCursor] = true
		params["cursor"] = page.NextCursor
	}
}
