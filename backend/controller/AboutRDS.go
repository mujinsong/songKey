package controller

import (
	"context"
	"log"
	"songKey/constants"
	"songKey/domain"
	"songKey/services"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/utils"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

func GetTableMes(ctx context.Context, c *app.RequestContext) {
	defaultHandler().GetTableMes(ctx, c)
}

func GetFieldMes(ctx context.Context, c *app.RequestContext) {
	defaultHandler().GetFieldMes(ctx, c)
}

func ChangeRdsDb(ctx context.Context, c *app.RequestContext) {
	defaultHandler().ChangeRdsDb(ctx, c)
}

func (h *Handler) GetTableMes(ctx context.Context, c *app.RequestContext) {
	if h.RDS == nil {
		respondErr(c, consts.StatusServiceUnavailable, constants.ERROR_DATABASE, "rds store is not initialized")
		return
	}
	tableMes, err := h.RDS.GetTables(ctx)
	if err != nil {
		log.Println("GetTableMes-err:", err)
		respondErr(c, consts.StatusInternalServerError, constants.ERROR_DATABASE, err.Error())
		return
	}
	respondOK(c, "done", utils.H{
		"result":   tableMes,
		"database": h.RDS.CurrentDB(),
	})
}

func (h *Handler) GetFieldMes(ctx context.Context, c *app.RequestContext) {
	if h.RDS == nil {
		respondErr(c, consts.StatusServiceUnavailable, constants.ERROR_DATABASE, "rds store is not initialized")
		return
	}
	var tables []string
	if err := c.BindJSON(&tables); err != nil {
		log.Println("GetFieldMes-bind-err:", err)
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "传参错误，bind解析失败")
		return
	}
	result, err := services.GetFieldMesWithStore(ctx, h.RDS, tables)
	if err != nil {
		log.Println("GetFieldMes-err:", err)
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
		return
	}
	respondOK(c, "done", utils.H{"result": result})
}

func (h *Handler) ChangeRdsDb(ctx context.Context, c *app.RequestContext) {
	if h.RDS == nil {
		respondErr(c, consts.StatusServiceUnavailable, constants.ERROR_DATABASE, "rds store is not initialized")
		return
	}
	name := strings.TrimSpace(c.Query("dbName"))
	if name == "" {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "dbName is required")
		return
	}
	log.Println("Now DB is", h.RDS.CurrentDB(), "changing to", name)
	if err := h.RDS.ChangeDB(ctx, name); err != nil {
		log.Println("change dbName error:", err)
		respondErr(c, consts.StatusBadRequest, constants.ERROR_DATABASE, err.Error())
		return
	}
	log.Println("changed DB to", h.RDS.CurrentDB())
	respondOK(c, "ok", utils.H{"result": h.RDS.CurrentDB()})
}

func (h *Handler) SyncRdsToGraph(ctx context.Context, c *app.RequestContext) {
	if h.RDS == nil {
		respondErr(c, consts.StatusServiceUnavailable, constants.ERROR_DATABASE, "rds store is not initialized")
		return
	}
	req := &domain.SyncRDSRequest{}
	if body, _ := c.Body(); hasJSONBody(body) {
		if err := c.BindJSON(req); err != nil {
			respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "传参错误，bind解析失败: "+err.Error())
			return
		}
	}
	res, err := services.SyncRDSToGraphWithStore(ctx, h.RDS, h.Graph, req)
	if err != nil {
		log.Println("SyncRdsToGraph-err:", err)
		respondErr(c, consts.StatusBadRequest, constants.ERROR_DATABASE, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": res})
}

func (h *Handler) ImportDDL(ctx context.Context, c *app.RequestContext) {
	req := &domain.ImportDDLRequest{}
	if err := c.BindJSON(req); err != nil {
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, "传参错误，bind解析失败: "+err.Error())
		return
	}
	res, err := services.ImportDDLWithStore(ctx, h.Graph, req)
	if err != nil {
		log.Println("ImportDDL-err:", err)
		respondErr(c, consts.StatusBadRequest, constants.INVALID_PARAMS, err.Error())
		return
	}
	respondOK(c, "success", utils.H{"result": res})
}
