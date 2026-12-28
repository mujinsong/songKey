package controller

import (
	"bytes"
	"context"
	"songKey/constants"
	"songKey/dao"
	"songKey/domain"
	"songKey/global"
	"songKey/mcpserver"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/utils"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

var processStartTime = time.Now()

// Handler holds injected dependencies for HTTP handlers.
type Handler struct {
	Graph       dao.GraphStore
	RDS         dao.RDSStore
	StorageMode string
	RDSOptional bool
	StartedAt   time.Time
	MCP         *mcpserver.Server
}

// SetRDSOptional propagates RDSOptional to both the HTTP handler and its MCP server.
func (h *Handler) SetRDSOptional(opt bool) {
	h.RDSOptional = opt
	if h.MCP != nil {
		h.MCP.RDSOptional = opt
	}
}

// NewHandler constructs a Handler with explicit GraphStore, RDSStore, and storage mode name.
func NewHandler(graph dao.GraphStore, rds dao.RDSStore, mode string) *Handler {
	return &Handler{
		Graph:       graph,
		RDS:         rds,
		StorageMode: mode,
		StartedAt:   processStartTime,
		MCP:         mcpserver.NewServer(graph, rds, mode),
	}
}

func defaultHandler() *Handler {
	mode := "neo4j"
	if global.ActiveConfig != nil && global.ActiveConfig.StorageMode != "" {
		mode = global.ActiveConfig.StorageMode
	}
	h := NewHandler(global.Graph, global.RDS, mode)
	if global.ActiveConfig != nil && global.ActiveConfig.RDSOptional {
		h.SetRDSOptional(true)
	}
	return h
}

func hasJSONBody(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func respondOK(c *app.RequestContext, msg string, attach utils.H) {
	c.JSON(consts.StatusOK, domain.Response{
		StatusCode: constants.SUCCESS,
		StatusMsg:  msg,
		Attach:     attach,
	})
}

func respondErr(c *app.RequestContext, httpStatus int, code int, msg string) {
	c.JSON(httpStatus, domain.Response{
		StatusCode: code,
		StatusMsg:  msg,
	})
}

// Health reports backend readiness and connectivity status for graph and RDS stores.
func (h *Handler) Health(ctx context.Context, c *app.RequestContext) {
	graphOK := false
	rdsOK := false
	var graphErr, rdsErr, currentDB string

	if h.Graph != nil {
		if err := h.Graph.Ping(ctx); err != nil {
			graphErr = err.Error()
		} else {
			graphOK = true
		}
	} else {
		graphErr = "graph store not configured"
	}

	if h.RDS != nil {
		currentDB = h.RDS.CurrentDB()
		if err := h.RDS.Ping(ctx); err != nil {
			rdsErr = err.Error()
		} else {
			rdsOK = true
		}
	} else if !h.RDSOptional {
		rdsErr = "rds store not configured"
	}

	status := "degraded"
	if graphOK && (rdsOK || (h.RDS == nil && h.RDSOptional)) {
		status = "healthy"
	}
	startedAt := h.StartedAt
	if startedAt.IsZero() {
		startedAt = processStartTime
	}

	attach := utils.H{
		"status":         status,
		"mode":           h.StorageMode,
		"graph_ok":       graphOK,
		"rds_ok":         rdsOK,
		"rds_db":         currentDB,
		"uptime_seconds": int64(time.Since(startedAt).Seconds()),
	}
	if h.RDSOptional {
		attach["rds_optional"] = true
	}
	if graphErr != "" {
		attach["graph_error"] = graphErr
	}
	if rdsErr != "" {
		attach["rds_error"] = rdsErr
	}
	respondOK(c, "ok", attach)
}
