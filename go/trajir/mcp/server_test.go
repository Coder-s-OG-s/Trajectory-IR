package mcp_test

import (
	"context"
	"testing"

	trajirmcp "github.com/Coder-s-OG-s/Trajectory-IR/go/trajir/mcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestServerInitializeVersion(t *testing.T) {
	tests := []struct {
		name string
		make func() *mcp.Server
		want string
	}{
		{
			name: "default NewServer uses fallback Version",
			make: trajirmcp.NewServer,
			want: trajirmcp.Version,
		},
		{
			name: "custom version passed in",
			make: func() *mcp.Server { return trajirmcp.NewServerWithVersion("v0.4.1") },
			want: "v0.4.1",
		},
		{
			name: "empty version falls back to Version",
			make: func() *mcp.Server { return trajirmcp.NewServerWithVersion("") },
			want: trajirmcp.Version,
		},
		{
			name: "whitespace version falls back to Version",
			make: func() *mcp.Server { return trajirmcp.NewServerWithVersion("   ") },
			want: trajirmcp.Version,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			server := tc.make()
			t1, t2 := mcp.NewInMemoryTransports()

			ss, err := server.Connect(ctx, t1, nil)
			if err != nil {
				t.Fatalf("server connect: %v", err)
			}
			defer ss.Close()

			c := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0.0.1"}, nil)
			cs, err := c.Connect(ctx, t2, nil)
			if err != nil {
				t.Fatalf("client connect: %v", err)
			}
			defer cs.Close()

			initRes := cs.InitializeResult()
			if initRes == nil || initRes.ServerInfo == nil {
				t.Fatalf("missing ServerInfo in initialize result: %+v", initRes)
			}
			if got := initRes.ServerInfo.Version; got != tc.want {
				t.Fatalf("serverInfo.version = %q, want %q", got, tc.want)
			}
		})
	}
}
