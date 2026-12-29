package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/adapters"
	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/contract"
)

func TestStdioServer_FullLifecycleAndTools(t *testing.T) {
	srv, err := NewServer(adapters.NewMock(), "1.0.0")
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"byok_profile_lookup","arguments":{"platform":"instagram","handle":"example_creator"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"byok_recent_posts","arguments":{"platform":"instagram","handle":"example_creator","limit":2}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"byok_topic_search","arguments":{"platform":"threads","query":"creator workflow","limit":2}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"byok_profile_lookup","arguments":{"platform":"invalid","handle":"example_creator"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(requests), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	// notifications/initialized produces no response, so 7 responses total.
	if len(lines) != 7 {
		t.Fatalf("expected 7 responses, got %d:\n%s", len(lines), out.String())
	}

	// Check tools/list annotations (id=3 -> index 2).
	var listResp struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				Annotations map[string]any `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 3 {
		t.Fatalf("expected 3 tools, got %d", len(listResp.Result.Tools))
	}
	for _, tool := range listResp.Result.Tools {
		if tool.Annotations["readOnlyHint"] != true || tool.Annotations["destructiveHint"] != false || tool.Annotations["idempotentHint"] != true || tool.Annotations["openWorldHint"] != true {
			t.Fatalf("unexpected annotations on %s: %+v", tool.Name, tool.Annotations)
		}
	}

	// Check byok_profile_lookup output (id=4 -> index 3).
	var callResp struct {
		Result struct {
			IsError           bool           `json:"isError"`
			StructuredContent map[string]any `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &callResp); err != nil {
		t.Fatalf("unmarshal tools/call: %v", err)
	}
	if callResp.Result.IsError {
		t.Fatalf("expected success on byok_profile_lookup")
	}
	if callResp.Result.StructuredContent["source"] != contract.SourceBYOKEnrichment {
		t.Fatalf("expected source=%q, got %v", contract.SourceBYOKEnrichment, callResp.Result.StructuredContent["source"])
	}
	if callResp.Result.StructuredContent["compliance_notice"] != contract.ComplianceNotice {
		t.Fatalf("missing compliance_notice")
	}

	// Check validation error returns isError: true (id=7 -> index 6).
	var errResp struct {
		Result struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[6]), &errResp); err != nil {
		t.Fatalf("unmarshal error call: %v", err)
	}
	if !errResp.Result.IsError {
		t.Fatal("expected isError=true for invalid platform")
	}
}
