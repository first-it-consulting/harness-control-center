package policy

import (
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

const mcpToolsBase = `
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: m}
spec:
  runtime: claude-code
  prompt: p
  mcp:
    servers:
      - {name: gmail, plugin: gmail-mcp, tools: [search_threads, Send_Message]}
      - {name: docs, plugin: docs-mcp}
  permissions:
    network:
      egress:
        - host: gmail.example.com
`

func TestAllowsMCPTool(t *testing.T) {
	e := mustEngine(t, mcpToolsBase)
	if !e.MCPToolLimited("gmail") {
		t.Error("gmail lists tools but is not limited")
	}
	if e.MCPToolLimited("docs") || e.MCPToolLimited("nope") {
		t.Error("a server without a list (or no server) is not limited")
	}
	// Listed names, in any case (gate actions already lower-case tool
	// names, so a server that spells them differently must still pass).
	for _, tool := range []string{"search_threads", "Search_Threads", "SEND_MESSAGE"} {
		if !e.AllowsMCPTool("gmail", tool) {
			t.Errorf("AllowsMCPTool(gmail, %s) = false, want true", tool)
		}
	}
	// Not listed, and a server the harness does not name: denied.
	for _, tt := range [][2]string{{"gmail", "delete_thread"}, {"nope", "search_threads"}, {"nope", "*"}} {
		if e.AllowsMCPTool(tt[0], tt[1]) {
			t.Errorf("AllowsMCPTool(%s, %s) = true, want false", tt[0], tt[1])
		}
	}
	// A server without a list keeps today's behaviour: every tool.
	if !e.AllowsMCPTool("docs", "whatever") {
		t.Error("a server without a list must allow every tool")
	}
}

func TestExplainMCPTools(t *testing.T) {
	lines := mustEngine(t, mcpToolsBase).Explain()
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Can call only these tools of the MCP server gmail: search_threads, Send_Message.") {
		t.Errorf("explain lacks the allowlist line:\n%s", joined)
	}
	if !strings.Contains(joined, "It can call every tool of the MCP server docs.") {
		t.Errorf("explain lacks the every-tool line:\n%s", joined)
	}
	// A list narrows what the agent may do, so the rating must not move
	// either way: with and without lists the risk is the same.
	plain := strings.Replace(mcpToolsBase, ", tools: [search_threads, Send_Message]", "", 1)
	withList, _ := mustEngine(t, mcpToolsBase).Risk()
	without, _ := mustEngine(t, plain).Risk()
	if withList != without {
		t.Errorf("risk with a tool list = %s, without = %s", withList, without)
	}
}

func TestApprovalPatternsAgainstToolList(t *testing.T) {
	// A gate naming a tool the list allows: fine, in any case.
	ok := strings.Replace(mcpToolsBase, "prompt: p\n", "prompt: p\n  approvals: {requireFor: [mcp.gmail.send_message, mcp.gmail.*, mcp.docs.delete_page]}\n", 1)
	h, err := spec.Parse([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckApprovalPatterns(&h.Spec); err != nil {
		t.Errorf("allowed tools gated: %v", err)
	}
	// A gate naming a tool the list does not allow: the allowlist refuses
	// the call, so there is nothing to approve.
	bad := strings.Replace(mcpToolsBase, "prompt: p\n", "prompt: p\n  approvals: {requireFor: [mcp.gmail.delete_thread]}\n", 1)
	h, err = spec.Parse([]byte(bad))
	if err != nil {
		t.Fatal(err)
	}
	err = CheckApprovalPatterns(&h.Spec)
	if err == nil || !strings.Contains(err.Error(), "gmail does not allow delete_thread, so there is nothing to approve") {
		t.Errorf("gate for an unlisted tool: %v", err)
	}
}
