package delegate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	a2atype "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// stubPeer is a real A2A JSON-RPC server whose SendMessage is scripted.
type stubPeer struct {
	a2asrv.RequestHandler
	reply func(*a2atype.SendMessageRequest) (a2atype.SendMessageResult, error)
}

func (p stubPeer) SendMessage(_ context.Context, req *a2atype.SendMessageRequest) (a2atype.SendMessageResult, error) {
	return p.reply(req)
}

type seen struct {
	mu      sync.Mutex
	path    string
	version string
	auth    string
}

func startPeer(t *testing.T, reply func(*a2atype.SendMessageRequest) (a2atype.SendMessageResult, error)) (*httptest.Server, *seen) {
	t.Helper()
	rec := &seen{}
	rpc := a2asrv.NewJSONRPCHandler(stubPeer{reply: reply})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.path, rec.version, rec.auth = r.URL.Path, r.Header.Get(a2atype.SvcParamVersion), r.Header.Get("Authorization")
		rec.mu.Unlock()
		rpc.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server, rec
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	if b.token != "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, s *Server, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: s.URL(), HTTPClient: &http.Client{Transport: bearer{token}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func newServer(t *testing.T, controlPlane string, peers ...string) *Server {
	t.Helper()
	s, err := New(Config{ControlPlaneURL: controlPlane, Namespace: "planeo", Peers: peers})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func callText(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range result.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			out = append(out, tc.Text)
		}
	}
	return strings.Join(out, "\n"), result.IsError
}

func TestListPeers(t *testing.T) {
	s := newServer(t, "http://unused", "observability", "cluster-reader")
	got, isErr := callText(t, connect(t, s, s.token), ListPeersTool, nil)
	if isErr || got != "cluster-reader\nobservability" {
		t.Fatalf("list_peers = %q, error %v", got, isErr)
	}
}

func TestAskAgentSendsA2AAndReturnsReply(t *testing.T) {
	var asked string
	peer, rec := startPeer(t, func(req *a2atype.SendMessageRequest) (a2atype.SendMessageResult, error) {
		if req.Message.Role != a2atype.MessageRoleUser {
			t.Errorf("role = %v, want user", req.Message.Role)
		}
		asked = req.Message.Parts[0].Text()
		return a2atype.NewMessage(a2atype.MessageRoleAgent, a2atype.NewTextPart("pod web-1 CrashLoopBackOff")), nil
	})
	s := newServer(t, peer.URL, "cluster-reader")
	got, isErr := callText(t, connect(t, s, s.token), AskAgentTool, map[string]any{"name": "cluster-reader", "message": "why is web-1 failing?"})
	if isErr || got != "pod web-1 CrashLoopBackOff" {
		t.Fatalf("ask_agent = %q, error %v", got, isErr)
	}
	if asked != "why is web-1 failing?" {
		t.Fatalf("peer received %q", asked)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.path != "/agents/planeo/cluster-reader/" || rec.version != "1.0" {
		t.Fatalf("request path %q, A2A-Version %q", rec.path, rec.version)
	}
	// Substrate swaps this placeholder for the Actor JWT only when the request carries it.
	if rec.auth != "Bearer placeholder" {
		t.Fatalf("peer request Authorization = %q, want the egress placeholder", rec.auth)
	}
}

func TestAskAgentReturnsTaskArtifacts(t *testing.T) {
	peer, _ := startPeer(t, func(*a2atype.SendMessageRequest) (a2atype.SendMessageResult, error) {
		return &a2atype.Task{ID: "t1", ContextID: "c1", Status: a2atype.TaskStatus{State: a2atype.TaskStateCompleted},
			Artifacts: []*a2atype.Artifact{{ID: "a1", Parts: []*a2atype.Part{a2atype.NewTextPart("evidence: OOMKilled")}}}}, nil
	})
	s := newServer(t, peer.URL, "cluster-reader")
	got, isErr := callText(t, connect(t, s, s.token), AskAgentTool, map[string]any{"name": "cluster-reader", "message": "status?"})
	if isErr || got != "evidence: OOMKilled" {
		t.Fatalf("ask_agent = %q, error %v", got, isErr)
	}
}

func TestAskAgentErrorPaths(t *testing.T) {
	for _, test := range []struct {
		name  string
		args  map[string]any
		reply func(*a2atype.SendMessageRequest) (a2atype.SendMessageResult, error)
		want  string
	}{
		{name: "undeclared peer never leaves the harness", args: map[string]any{"name": "billing", "message": "hi"}, want: "not a declared peer"},
		{name: "empty message", args: map[string]any{"name": "cluster-reader", "message": " "}, want: "message is required"},
		{name: "control plane denies", args: map[string]any{"name": "cluster-reader", "message": "hi"},
			reply: func(*a2atype.SendMessageRequest) (a2atype.SendMessageResult, error) {
				return nil, a2atype.ErrUnauthorized
			}, want: "failed"},
		{name: "peer task failed", args: map[string]any{"name": "cluster-reader", "message": "hi"},
			reply: func(*a2atype.SendMessageRequest) (a2atype.SendMessageResult, error) {
				return &a2atype.Task{ID: "t", ContextID: "c", Status: a2atype.TaskStatus{State: a2atype.TaskStateFailed,
					Message: a2atype.NewMessage(a2atype.MessageRoleAgent, a2atype.NewTextPart("quota exceeded"))}}, nil
			}, want: "quota exceeded"},
		{name: "peer needs input", args: map[string]any{"name": "cluster-reader", "message": "hi"},
			reply: func(*a2atype.SendMessageRequest) (a2atype.SendMessageResult, error) {
				return &a2atype.Task{ID: "t", ContextID: "c", Status: a2atype.TaskStatus{State: a2atype.TaskStateInputRequired}}, nil
			}, want: "cannot continue unattended"},
		{name: "empty reply", args: map[string]any{"name": "cluster-reader", "message": "hi"},
			reply: func(*a2atype.SendMessageRequest) (a2atype.SendMessageResult, error) {
				return a2atype.NewMessage(a2atype.MessageRoleAgent), nil
			}, want: "no text"},
	} {
		t.Run(test.name, func(t *testing.T) {
			url := "http://unused"
			if test.reply != nil {
				peer, _ := startPeer(t, test.reply)
				url = peer.URL
			}
			s := newServer(t, url, "cluster-reader")
			got, isErr := callText(t, connect(t, s, s.token), AskAgentTool, test.args)
			if !isErr || !strings.Contains(got, test.want) {
				t.Fatalf("ask_agent = %q, error %v; want error containing %q", got, isErr, test.want)
			}
		})
	}
}

func TestServerRejectsMissingToken(t *testing.T) {
	s := newServer(t, "http://unused", "cluster-reader")
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	if session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: s.URL(), HTTPClient: &http.Client{Transport: bearer{}}}, nil); err == nil {
		_ = session.Close()
		t.Fatal("connected without the bearer token")
	}
}

func TestNewRequiresPeersNamespaceAndControlPlane(t *testing.T) {
	for _, cfg := range []Config{
		{Namespace: "ns", ControlPlaneURL: "http://cp"},
		{Peers: []string{"a"}, ControlPlaneURL: "http://cp"},
		{Peers: []string{"a"}, Namespace: "ns"},
	} {
		if s, err := New(cfg); err == nil {
			_ = s.Close()
			t.Fatalf("New(%+v) succeeded", cfg)
		}
	}
}
