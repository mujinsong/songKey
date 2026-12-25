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

func CreateNode(ctx context.Context, c *app.RequestContext) {
	defaultHandler().CreateNode(ctx, c)
}

func SetNodes(ctx context.Context, c *app.RequestContext) {
	defaultHandler().SetNodes(ctx, c)
}

func MatchNode(ctx context.Context, c *app.RequestContext) {
	defaultHandler().MatchNode(ctx, c)
}

func DeleteNodes(ctx context.Context, c *app.RequestContext) {
	defaultHandler().DeleteNodes(ctx, c)
}

func (h *Handler) GetGraph(ctx context.Context, c *app.RequestContext) {
	label := strings.TrimSpace(c.Query("label"))
	res, err := services.GetGraphFilteredWithStore(ctx, h.Graph, label)
	if err != nil {
		log.Println("GetGraph-err:", err)
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": res})
}

func (h *Handler) ExportGraph(ctx context.Context, c *app.RequestContext) {
	snap, err := services.ExportGraphWithStore(ctx, h.Graph)
	if err != nil {
		log.Println("ExportGraph-err:", err)
		respondErr(c, consts.StatusInternalServerError, constants.ERROR, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": snap})
}

func (h *Handler) ImportGraph(ctx context.Context, c *app.RequestContext) {
	var snap domain.GraphSnapshot
	if err := c.BindJSON(&snap); err != nil {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "传参错误，解析快照失败: "+err.Error())
		return
	}
	if strings.TrimSpace(snap.Mode) == "" {
		snap.Mode = strings.TrimSpace(c.Query("mode"))
	}
	res, err := services.ImportGraphWithStore(ctx, h.Graph, &snap)
	if err != nil {
		log.Println("ImportGraph-err:", err)
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": res})
}

func (h *Handler) ClearGraph(ctx context.Context, c *app.RequestContext) {
	res, err := services.ClearGraphWithStore(ctx, h.Graph)
	if err != nil {
		log.Println("ClearGraph-err:", err)
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": res})
}

func (h *Handler) CreateNode(ctx context.Context, c *app.RequestContext) {
	body, _ := c.Body()
	nodes, err := myUtils.NodesGet(body)
	if err != nil || len(nodes) == 0 {
		msg := "传参错误，解析失败"
		if err != nil {
			msg = "传参错误，解析失败: " + err.Error()
		}
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, msg)
		return
	}

	result := make([]*domain.Result, 0, len(nodes))
	var errs []string
	for _, node := range nodes {
		res, err := services.CreateNodeWithStore(ctx, h.Graph, node)
		if err != nil {
			log.Println("CreateNode-err:", err)
			errs = append(errs, err.Error())
			continue
		}
		result = append(result, res)
	}
	if len(result) == 0 && len(errs) > 0 {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, errs[0])
		return
	}
	attach := utils.H{"result": result}
	if len(errs) > 0 {
		attach["errors"] = errs
	}
	respondOK(c, "success", attach)
}

func (h *Handler) SetNodes(ctx context.Context, c *app.RequestContext) {
	body, _ := c.Body()
	nodes, err := myUtils.NodesGet(body)
	if err != nil || len(nodes) == 0 {
		msg := "传参错误，解析失败"
		if err != nil {
			msg += ": " + err.Error()
		}
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, msg)
		return
	}

	result := make([]*domain.Result, 0, len(nodes))
	var errs []string
	for _, node := range nodes {
		if node.Id < 0 {
			log.Println("SetNode: node.Id < 0")
			errs = append(errs, "node id >= 0 is required")
			continue
		}
		res, err := services.SetNodeWithStore(ctx, h.Graph, node)
		if err != nil {
			log.Println("SetNode-err:", err)
			errs = append(errs, err.Error())
			continue
		}
		result = append(result, res)
	}
	if len(result) == 0 && len(errs) > 0 {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, errs[0])
		return
	}
	attach := utils.H{"result": result}
	if len(errs) > 0 {
		attach["errors"] = errs
	}
	respondOK(c, "success", attach)
}

func (h *Handler) MatchNode(ctx context.Context, c *app.RequestContext) {
	node := domain.NewNode()
	if body, _ := c.Body(); hasJSONBody(body) {
		if err := c.BindJSON(node); err != nil {
			log.Println("MatchNode-bind-err:", err)
			respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "传参错误，bind解析失败")
			return
		}
	}
	result, err := services.MatchNodeWithStore(ctx, h.Graph, node)
	if err != nil {
		log.Println("MatchNode-err:", err)
		if errors.Is(err, myUtils.ErrInvalidIdentifier) {
			respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
			return
		}
		respondErr(c, consts.StatusInternalServerError, constants.ERROR, "MatchNode失败: "+err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": result})
}

func (h *Handler) DeleteNodes(ctx context.Context, c *app.RequestContext) {
	body, _ := c.Body()
	nodes, err := myUtils.NodesGet(body)
	if err != nil || len(nodes) == 0 {
		msg := "传参错误，解析失败"
		if err != nil {
			msg += ": " + err.Error()
		}
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, msg)
		return
	}
	result, err := services.DeleteNodesWithStore(ctx, h.Graph, nodes)
	if err != nil {
		log.Println("DeleteNodes-err:", err)
		if errors.Is(err, domain.ErrEmptySelector) || errors.Is(err, myUtils.ErrInvalidIdentifier) {
			respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
			return
		}
		respondErr(c, consts.StatusInternalServerError, constants.ERROR, "deleteNodes失败: "+err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": result})
}
