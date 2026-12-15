package controller

import (
	"context"
	"songKey/mcpserver"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

func (h *Handler) mcpServer() *mcpserver.Server {
	if h.MCP != nil {
		return h.MCP
	}
	return mcpserver.NewServer(h.Graph, h.RDS, h.StorageMode)
}

// HandleMCPPost handles Streamable HTTP JSON-RPC 2.0 requests and notifications on POST /mcp.
func (h *Handler) HandleMCPPost(ctx context.Context, c *app.RequestContext) {
	body, _ := c.Body()
	respBytes, hasResponse, errCode := h.mcpServer().HandleHTTPPayload(ctx, body)
	if !hasResponse {
		c.Status(consts.StatusAccepted)
		return
	}
	status := consts.StatusOK
	if errCode == mcpserver.CodeParseError {
		status = consts.StatusBadRequest
	}
	c.Data(status, "application/json; charset=utf-8", respBytes)
}

// HandleMCPGet rejects SSE GET streams cleanly (stateless Streamable HTTP POST server).
func (h *Handler) HandleMCPGet(ctx context.Context, c *app.RequestContext) {
	c.Header("Allow", "POST, DELETE, OPTIONS")
	c.Status(consts.StatusMethodNotAllowed)
}

// HandleMCPDelete handles stateless session termination on DELETE /mcp.
func (h *Handler) HandleMCPDelete(ctx context.Context, c *app.RequestContext) {
	c.Status(consts.StatusNoContent)
}
