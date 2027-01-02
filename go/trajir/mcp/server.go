// Package mcp implements a Model Context Protocol server for Trajectory IR.
//
// It is a thin adapter over trajir/client and trajir/tir. Hosts such as Claude
// Code and Cursor talk MCP; this package never reimplements durable execution
// or invents node kinds. See docs/INTEGRATIONS.md at the repository root.
package mcp

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Version is the fallback MCP server implementation version (not the IR package
// format) used when the caller does not pass a build version.
const Version = "dev"

// ServerName is the MCP implementation name advertised to hosts.
const ServerName = "trajectory-ir"

// NewServer builds a configured MCP server with Trajectory IR tools registered,
// reporting Version as the implementation version.
func NewServer() *mcp.Server {
	return NewServerWithVersion(Version)
}

// NewServerWithVersion builds a configured MCP server with Trajectory IR tools
// registered, reporting version as the implementation version. An empty or
// whitespace-only version falls back to Version.
func NewServerWithVersion(version string) *mcp.Server {
	if strings.TrimSpace(version) == "" {
		version = Version
	}
	server := mcp.NewServer(&mcp.Implementation{
		Name:    ServerName,
		Version: version,
	}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "trajectory_status",
		Description: "Summarize a trajectory NodeLog: node counts by kind, seal count, and paths.",
	}, toolStatus)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "trajectory_export_tir",
		Description: "Export a trajectory to a portable .tir package (thin mode by default).",
	}, toolExportTIR)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "trajectory_import_tir",
		Description: "Load and hash-verify a .tir package (does not write into a NodeLog).",
	}, toolImportTIR)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "trajectory_verify_signature",
		Description: "Verify an optional trajir-pkg-sig-v1 package signature (unsigned packages are OK unless require_signature is true).",
	}, toolVerifySignature)

	return server
}

// RunStdio runs the server until the MCP client disconnects, reporting Version.
func RunStdio(ctx context.Context) error {
	return RunStdioWithVersion(ctx, Version)
}

// RunStdioWithVersion runs the server reporting version until the MCP client disconnects.
func RunStdioWithVersion(ctx context.Context, version string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return NewServerWithVersion(version).Run(ctx, &mcp.StdioTransport{})
}
