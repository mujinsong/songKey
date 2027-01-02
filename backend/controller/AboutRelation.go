package controller

import (
	"context"
	"errors"
	"log"
	"songKey/constants"
	"songKey/domain"
	"songKey/myUtils"
	"songKey/services"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/utils"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

// CreateRelation creates a directed relationship between two existing nodes.
func CreateRelation(ctx context.Context, c *app.RequestContext) {
	defaultHandler().CreateRelation(ctx, c)
}

func (h *Handler) CreateRelation(ctx context.Context, c *app.RequestContext) {
	relationCreate := domain.NewRelation()
	if err := c.BindJSON(relationCreate); err != nil {
		log.Println("CreateRelation-Bind Fail:", err)
		respondErr(c, consts.StatusBadRequest, constants.ERROR_UNMARSHAL_JSON, err.Error())
		return
	}
	res, err := services.CreateRelationWithStore(ctx, h.Graph, relationCreate)
	if err != nil {
		log.Println("CreateRelation-cypher Fail:", err)
		respondErr(c, consts.StatusBadRequest, constants.ERROR_CALL_API, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": res})
}

func (h *Handler) MatchRelation(ctx context.Context, c *app.RequestContext) {
	rel := domain.NewRelation()
	if body, _ := c.Body(); hasJSONBody(body) {
		if err := c.BindJSON(rel); err != nil {
			log.Println("MatchRelation-Bind Fail:", err)
			respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
			return
		}
	}
	res, err := services.MatchRelationWithStore(ctx, h.Graph, rel)
	if err != nil {
		log.Println("MatchRelation-Fail:", err)
		if errors.Is(err, myUtils.ErrInvalidIdentifier) || strings.Contains(err.Error(), "node degree must be >= 1") {
			respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
			return
		}
		respondErr(c, consts.StatusInternalServerError, constants.ERROR, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": res})
}

func (h *Handler) SetRelation(ctx context.Context, c *app.RequestContext) {
	rel := domain.NewRelation()
	if err := c.BindJSON(rel); err != nil {
		log.Println("SetRelation-Bind Fail:", err)
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
		return
	}
	res, err := services.SetRelationWithStore(ctx, h.Graph, rel)
	if err != nil {
		log.Println("SetRelation-Fail:", err)
		msg := err.Error()
		if errors.Is(err, myUtils.ErrInvalidIdentifier) ||
			strings.Contains(msg, "selector") ||
			strings.Contains(msg, "not found") ||
			strings.Contains(msg, "matched multiple") ||
			strings.Contains(msg, "id >= 0") ||
			strings.Contains(msg, "node degree must be >= 1") {
			respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, msg)
			return
		}
		respondErr(c, consts.StatusInternalServerError, constants.ERROR, msg)
		return
	}
	respondOK(c, "success", utils.H{"result": res})
}

func (h *Handler) DeleteRelations(ctx context.Context, c *app.RequestContext) {
	req := &domain.DeleteRelationsRequest{}
	if err := c.BindJSON(req); err != nil {
		log.Println("DeleteRelations-Bind Fail:", err)
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
		return
	}
	if len(req.Ids) == 0 && len(req.Relations) == 0 {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "ids or relations must not be empty")
		return
	}
	res, err := services.DeleteRelationsWithStore(ctx, h.Graph, req)
	if err != nil {
		log.Println("DeleteRelations-Fail:", err)
		if errors.Is(err, domain.ErrEmptySelector) || errors.Is(err, myUtils.ErrInvalidIdentifier) || strings.Contains(err.Error(), "node degree must be >= 1") {
			respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
			return
		}
		respondErr(c, consts.StatusInternalServerError, constants.ERROR, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": res})
}
