package main

import (
	"context"
	"io/fs"
	"mime"
	"path/filepath"
	"songKey/config"
	"songKey/controller"
	"songKey/dao"
	"songKey/global"
	"songKey/myUtils"
	"songKey/web"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/utils"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

// Dependencies holds the stores and configuration wired into the HTTP server.
type Dependencies struct {
	Config *config.Config
	Graph  dao.GraphStore
	RDS    dao.RDSStore
}

// NewServer creates and configures a Hertz server without starting the listen loop.
func NewServer(deps *Dependencies) *server.Hertz {
	addr := ":8888"
	if deps != nil && deps.Config != nil && deps.Config.ServerAddr != "" {
		addr = deps.Config.ServerAddr
	}
	r := server.Default(
		server.WithHostPorts(addr),
		server.WithMaxRequestBodySize(16*1024*1024),
	)
	r.Use(myUtils.RequestLoggerMiddleware)
	r.Use(myUtils.CORSMiddleware)
	r.Use(myUtils.GlobalErrorHandler)
	RegisterRoutes(r, deps)
	return r
}

// StartRouter starts the HTTP server using globally initialized stores and config.
func StartRouter() {
	deps := &Dependencies{
		Config: global.ActiveConfig,
		Graph:  global.Graph,
		RDS:    global.RDS,
	}
	r := NewServer(deps)
	r.Spin()
}

// RegisterRoutes registers all API and embedded web UI routes on r.
func RegisterRoutes(r *server.Hertz, deps *Dependencies) {
	mode := "neo4j"
	var graphStore dao.GraphStore
	var rdsStore dao.RDSStore
	if deps != nil {
		if deps.Config != nil && deps.Config.StorageMode != "" {
			mode = deps.Config.StorageMode
		}
		graphStore = deps.Graph
		rdsStore = deps.RDS
	}
	h := controller.NewHandler(graphStore, rdsStore, mode)
	if deps != nil && deps.Config != nil && deps.Config.RDSOptional {
		h.SetRDSOptional(true)
	}

	r.GET("/ping", func(c context.Context, ctx *app.RequestContext) {
		ctx.JSON(consts.StatusOK, utils.H{"message": "pong"})
	})
	r.GET("/health", h.Health)
	r.GET("/graph", h.GetGraph)
	r.GET("/exportGraph", h.ExportGraph)
	r.POST("/importGraph", h.ImportGraph)
	r.POST("/clearGraph", h.ClearGraph)

	// Node routes
	r.POST("/createNode", h.CreateNode)
	r.POST("/setNode", h.SetNodes)
	r.POST("/matchNode", h.MatchNode)
	r.POST("/deleteNodes", h.DeleteNodes)

	// Relation routes
	r.POST("/createRelation", h.CreateRelation)
	r.POST("/matchRelation", h.MatchRelation)
	r.POST("/setRelation", h.SetRelation)
	r.POST("/deleteRelations", h.DeleteRelations)

	// Path, SQL & Impact routes
	r.POST("/queryPath", h.QueryPath)
	r.POST("/generateSql", h.GenerateSQL)
	r.POST("/impactAnalysis", h.ImpactAnalysis)

	// MCP Streamable HTTP endpoint
	r.POST("/mcp", h.HandleMCPPost)
	r.GET("/mcp", h.HandleMCPGet)
	r.DELETE("/mcp", h.HandleMCPDelete)

	// RDS metadata, DDL & sync routes (preserving original /ChangeRdsDb alias)
	r.GET("/getTableMessage", h.GetTableMes)
	r.POST("/getFieldMessage", h.GetFieldMes)
	r.GET("/ChangeRdsDb", h.ChangeRdsDb)
	r.GET("/changeRdsDb", h.ChangeRdsDb)
	r.POST("/syncRdsToGraph", h.SyncRdsToGraph)
	r.POST("/importDdl", h.ImportDDL)

	// Embedded Web UI
	registerWebRoutes(r)
}

func registerWebRoutes(r *server.Hertz) {
	r.GET("/favicon.ico", func(ctx context.Context, c *app.RequestContext) {
		c.Status(consts.StatusNoContent)
	})

	r.GET("/", func(ctx context.Context, c *app.RequestContext) {
		data, err := fs.ReadFile(web.AssetsFS, "index.html")
		if err != nil {
			c.String(consts.StatusNotFound, "index.html not found")
			return
		}
		c.Data(consts.StatusOK, "text/html; charset=utf-8", data)
	})

	r.GET("/assets/:file", func(ctx context.Context, c *app.RequestContext) {
		file := filepath.Base(c.Param("file"))
		data, err := fs.ReadFile(web.AssetsFS, filepath.ToSlash(filepath.Join("assets", file)))
		if err != nil {
			c.String(consts.StatusNotFound, "asset not found")
			return
		}
		contentType := mime.TypeByExtension(filepath.Ext(file))
		if contentType == "" {
			switch filepath.Ext(file) {
			case ".css":
				contentType = "text/css; charset=utf-8"
			case ".js":
				contentType = "application/javascript; charset=utf-8"
			default:
				contentType = "application/octet-stream"
			}
		}
		c.Data(consts.StatusOK, contentType, data)
	})
}
