// Package delegate hosts the in-process MCP server that lets a Claude harness
// agent call a declared peer Agent over A2A (Planeo fork patch, option C in
// planeodev/planeo-infra knowledge/decisions/
// agent-to-agent-on-kagent-1-0-templateref-vs-declared-agentref.md).
//
// The compiler writes the peers declared in the kagent.planeo.dev/agent-refs
// annotation into the harness config. This server exposes them as two tools,
// list_peers and ask_agent, and sends an A2A 1.0 SendMessage to
// <control plane>/agents/<namespace>/<peer>/. It adds no credential: Substrate's
// egress rule for the control-plane origin stamps the Actor JWT on the wire, and
// the control plane (runtimeauth/delegation.go) authorizes every call again, so
// the peer list here is a convenience and a first guard, never the authority.
package delegate

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	a2atype "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

// ServerName is the MCP server name Claude sees: tools are mcp__kagent_delegate__*.
const ServerName = "kagent_delegate"

const (
	ListPeersTool = "list_peers"
	AskAgentTool  = "ask_agent"

	// defaultCallTimeout bounds one peer turn; a peer is a full agent run.
	defaultCallTimeout = 10 * time.Minute
	maxReplyBytes      = 256 << 10
)

// Config selects the peers and the control plane to dial.
type Config struct {
	ControlPlaneURL string
	Namespace       string
	Peers           []string
	// HTTPClient is optional (tests); the default has no overall timeout, calls are bounded per request.
	HTTPClient  *http.Client
	CallTimeout time.Duration
}

// Server is the loopback MCP server.
type Server struct {
	cfg      Config
	token    string
	listener net.Listener
	server   *http.Server
}

type askInput struct {
	Name    string `json:"name" jsonschema:"the peer Agent to ask, one of list_peers"`
	Message string `json:"message" jsonschema:"the self-contained request for the peer"`
}

type listInput struct{}

// New starts the server on a random loopback port.
func New(cfg Config) (*Server, error) {
	if len(cfg.Peers) == 0 || strings.TrimSpace(cfg.Namespace) == "" || strings.TrimSpace(cfg.ControlPlaneURL) == "" {
		return nil, fmt.Errorf("delegate server requires peers, namespace and control plane URL")
	}
	cfg.Peers = slices.Sorted(slices.Values(cfg.Peers))
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{}
	}
	if cfg.CallTimeout <= 0 {
		cfg.CallTimeout = defaultCallTimeout
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for delegate MCP: %w", err)
	}
	s := &Server{cfg: cfg, token: uuid.NewString(), listener: listener}
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "kagent-delegate", Version: "1"}, nil)
	mcp.AddTool(mcpServer, &mcp.Tool{Name: ListPeersTool, Description: "List the peer agents you may delegate to with ask_agent."}, s.listPeers)
	mcp.AddTool(mcpServer, &mcp.Tool{Name: AskAgentTool, Description: "Ask a peer agent (see list_peers) to do part of the work. " +
		"Send a self-contained message; the peer's answer is returned as text. Quote its evidence rather than paraphrasing it."}, s.askAgent)
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer }, nil))
	s.server = &http.Server{Handler: s.authorize(mux), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = s.server.Serve(listener) }()
	return s, nil
}

func (s *Server) URL() string { return "http://" + s.listener.Addr().String() + "/mcp" }
func (s *Server) Headers() map[string]string {
	return map[string]string{"Authorization": "Bearer " + s.token}
}
func (s *Server) Close() error { return s.server.Close() }

func (s *Server) authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte("Bearer "+s.token), []byte(r.Header.Get("Authorization"))) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) listPeers(context.Context, *mcp.CallToolRequest, *listInput) (*mcp.CallToolResult, any, error) {
	return text(strings.Join(s.cfg.Peers, "\n"), false), nil, nil
}

func (s *Server) askAgent(ctx context.Context, _ *mcp.CallToolRequest, in *askInput) (*mcp.CallToolResult, any, error) {
	name, message := strings.TrimSpace(in.Name), strings.TrimSpace(in.Message)
	if !slices.Contains(s.cfg.Peers, name) {
		return text(fmt.Sprintf("%q is not a declared peer; use one of: %s", name, strings.Join(s.cfg.Peers, ", ")), true), nil, nil
	}
	if message == "" {
		return text("message is required", true), nil, nil
	}
	reply, err := s.send(ctx, name, message)
	if err != nil {
		return text(fmt.Sprintf("ask_agent %s failed: %v", name, err), true), nil, nil
	}
	return text(reply, false), nil, nil
}

// Endpoint is the A2A JSON-RPC endpoint of a peer on the control plane.
func (s *Server) Endpoint(peer string) string {
	return strings.TrimRight(s.cfg.ControlPlaneURL, "/") + "/agents/" + s.cfg.Namespace + "/" + peer + "/"
}

func (s *Server) send(ctx context.Context, peer, message string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.CallTimeout)
	defer cancel()
	client, err := a2aclient.NewFromEndpoints(ctx,
		[]*a2atype.AgentInterface{a2atype.NewAgentInterface(s.Endpoint(peer), a2atype.TransportProtocolJSONRPC)},
		a2aclient.WithJSONRPCTransport(withCredentialPlaceholder(s.cfg.HTTPClient)),
		// The URL names the peer; a tenant derived from this agent's own request must not leak in.
		a2aclient.WithConfig(a2aclient.Config{DisableTenantPropagation: true}))
	if err != nil {
		return "", fmt.Errorf("create A2A client: %w", err)
	}
	// a2a-go stamps A2A-Version: 1.0 on every request.
	result, err := client.SendMessage(ctx, &a2atype.SendMessageRequest{
		Message: a2atype.NewMessage(a2atype.MessageRoleUser, a2atype.NewTextPart(message)),
	})
	if err != nil {
		return "", err
	}
	return replyText(result)
}

// credentialPlaceholder is the value the Substrate egress rule for the control-plane origin replaces with the
// Actor JWT. Substrate replaces a header only when the request already carries it (HttpRuleEffects.replace_headers),
// so a request without Authorization reaches the controller unauthenticated and is answered 401.
const credentialPlaceholder = "Bearer placeholder"

type placeholderTransport struct{ next http.RoundTripper }

func (t placeholderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", credentialPlaceholder)
	return t.next.RoundTrip(r)
}

// withCredentialPlaceholder returns a copy of client whose requests carry the Authorization placeholder.
func withCredentialPlaceholder(client *http.Client) *http.Client {
	next := client.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	clone := *client
	clone.Transport = placeholderTransport{next: next}
	return &clone
}

// replyText extracts the peer's answer from a Message or a Task result.
func replyText(result a2atype.SendMessageResult) (string, error) {
	var out string
	switch r := result.(type) {
	case *a2atype.Message:
		out = partsText(r.Parts)
	case *a2atype.Task:
		switch r.Status.State {
		case a2atype.TaskStateFailed, a2atype.TaskStateRejected, a2atype.TaskStateCanceled:
			return "", fmt.Errorf("peer task %s: %s", r.Status.State, statusText(r.Status))
		case a2atype.TaskStateInputRequired, a2atype.TaskStateAuthRequired:
			return "", fmt.Errorf("peer needs %s (human approval or input) and cannot continue unattended: %s", r.Status.State, statusText(r.Status))
		}
		var parts []string
		for _, artifact := range r.Artifacts {
			if t := partsText(artifact.Parts); t != "" {
				parts = append(parts, t)
			}
		}
		out = strings.Join(parts, "\n\n")
		if out == "" {
			out = statusText(r.Status)
		}
	default:
		return "", fmt.Errorf("unexpected A2A result %T", result)
	}
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("peer returned no text")
	}
	if len(out) > maxReplyBytes {
		out = out[:maxReplyBytes] + "\n[reply truncated]"
	}
	return out, nil
}

func statusText(status a2atype.TaskStatus) string {
	if status.Message == nil {
		return ""
	}
	return partsText(status.Message.Parts)
}

func partsText(parts []*a2atype.Part) string {
	var texts []string
	for _, part := range parts {
		if t := part.Text(); t != "" {
			texts = append(texts, t)
		}
	}
	return strings.Join(texts, "\n")
}

func text(s string, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}, IsError: isError}
}
