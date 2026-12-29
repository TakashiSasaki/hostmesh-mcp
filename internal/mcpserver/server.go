package mcpserver

import (
	"context"
	"errors"

	"github.com/TakashiSasaki/hostmesh-mcp/internal/status"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Backend interface {
	List() []status.Host
	Get(context.Context, status.Query) (status.Result, error)
}

type hostList struct {
	Hosts []status.Host `json:"hosts"`
}

type serverVersion struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func statusError(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error("DEADLINE_EXCEEDED", "status request timed out")
	case errors.Is(err, context.Canceled):
		return status.Error("CANCELED", "status request was canceled")
	default:
		return err
	}
}

func New(version string, backend Backend) *mcp.Server {
	const serverName = "hostmesh-mcp"
	server := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: version}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "server_version", Description: "Get the version of the connected MCP server.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, serverVersion, error) {
			return nil, serverVersion{Name: serverName, Version: version}, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "host_list", Description: "List known hosts, current routes and verified mTLS directory record expiry, without sampling hosts. is_local identifies the node serving this MCP connection. Use mesh_overview to compare live metrics.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, hostList, error) {
			return nil, hostList{Hosts: backend.List()}, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "host_status", Description: "Read one host. Omit target for local. Select system (OS and kernel), cpu, memory, filesystems, swap, network, processes, storage (mounts and devices), clock, services (configured names) or history (up to five minutes of CPU and memory since startup, opt-in on target). For history check enabled, samples and missing values. For top processes use sections [\"processes\"], process_sort cpu or memory and process_limit 5. Use mesh_overview to compare hosts.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(ctx context.Context, _ *mcp.CallToolRequest, q status.Query) (*mcp.CallToolResult, status.Result, error) {
			result, err := backend.Get(ctx, q)
			return nil, result, statusError(err)
		})
	addMeshOverview(server, backend)
	return server
}
