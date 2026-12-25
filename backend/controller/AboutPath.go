package controller

import (
	"context"
	"log"
	"songKey/constants"
	"songKey/domain"
	"songKey/services"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/utils"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

func QueryPath(ctx context.Context, c *app.RequestContext) {
	defaultHandler().QueryPath(ctx, c)
}

func (h *Handler) QueryPath(ctx context.Context, c *app.RequestContext) {
	query := domain.NewRelationQuery()
	if err := c.BindJSON(query); err != nil {
		log.Println("controller-QueryPath-bindErr:", err)
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "bind error: "+err.Error())
		return
	}
	hasStart := len(query.StartNode) > 0 || len(query.StartFields) > 0 || (query.FromNode != nil && query.FromNode.HasSelector())
	hasEnd := len(query.EndNode) > 0 || len(query.EndFields) > 0 || (query.ToNode != nil && query.ToNode.HasSelector())
	if !hasStart || !hasEnd {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "start_node/start_fields and end_node/end_fields must both be non-empty")
		return
	}
	result, err := services.QueryPathWithStore(ctx, h.Graph, query)
	if err != nil {
		log.Println("controller-QueryPath-error:", err)
		respondErr(c, consts.StatusBadRequest, constants.ERROR, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": result})
}

func (h *Handler) GenerateSQL(ctx context.Context, c *app.RequestContext) {
	req := &domain.GenerateSQLRequest{}
	if err := c.BindJSON(req); err != nil {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "bind error: "+err.Error())
		return
	}
	sqlRes, err := services.GenerateSQLWithStore(ctx, h.Graph, req)
	if err != nil {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": sqlRes})
}

func (h *Handler) ImpactAnalysis(ctx context.Context, c *app.RequestContext) {
	req := &domain.ImpactAnalysisRequest{}
	if err := c.BindJSON(req); err != nil {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "bind error: "+err.Error())
		return
	}
	res, err := services.AnalyzeImpactWithStore(ctx, h.Graph, req)
	if err != nil {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": res})
}
