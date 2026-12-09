package admin

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/dujiao-next/internal/http/handlers/shared"
	"github.com/dujiao-next/internal/http/response"
	"github.com/dujiao-next/internal/repository"
	"github.com/dujiao-next/internal/service"

	"github.com/gin-gonic/gin"
)

// AdminResendLabEmailRequest 管理端单码重发邮件请求
type AdminResendLabEmailRequest struct {
	Email string `json:"email"`
}

// AdminSaveLabPlanRulesRequest 管理端保存 SKU 套餐规则请求
type AdminSaveLabPlanRulesRequest struct {
	Rules []service.LabPlanRule `json:"rules" binding:"required"`
}

// GetLabEntitlements 分页查询实验室激活码台账
func (h *Handler) GetLabEntitlements(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	page, pageSize = shared.NormalizePagination(page, pageSize)

	items, total, err := h.LabEntitlementService.AdminListEntitlements(repository.LabEntitlementListFilter{
		Keyword:  strings.TrimSpace(c.Query("keyword")),
		PlanSlug: strings.TrimSpace(c.Query("plan_slug")),
		Status:   strings.TrimSpace(c.Query("status")),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "查询实验室会员台账失败", err)
		return
	}
	response.SuccessWithPage(c, items, response.BuildPagination(page, pageSize, total))
}

// CreateLabEntitlement 管理端手动发码
func (h *Handler) CreateLabEntitlement(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	var req service.AdminManualGrantLabInput
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	item, err := h.LabEntitlementService.AdminManualGrant(req)
	if err != nil {
		if errors.Is(err, service.ErrLabEntitlementInvalid) {
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "参数有误：请检查套餐编码、邮箱或有效期格式", nil)
			return
		}
		shared.RespondErrorWithMsg(c, response.CodeInternal, "手动签发激活码失败", err)
		return
	}
	response.Success(c, item)
}

// UpdateLabEntitlement 管理端修改激活码（改期/设永久/延期/停用启用/设备上限/邮箱备注）
func (h *Handler) UpdateLabEntitlement(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	id, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id == 0 {
		shared.RespondErrorWithMsg(c, response.CodeBadRequest, "无效的权益 ID", nil)
		return
	}
	var req service.AdminUpdateLabEntitlementInput
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	item, err := h.LabEntitlementService.AdminUpdateEntitlement(uint(id), req)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrLabEntitlementNotFound):
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "激活码记录不存在", nil)
		case errors.Is(err, service.ErrLabEntitlementInvalid):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "更新参数无效，请检查日期、邮箱或设备上限", nil)
		default:
			shared.RespondErrorWithMsg(c, response.CodeInternal, "更新激活码失败", err)
		}
		return
	}
	response.Success(c, item)
}

// UnbindLabEntitlementDevices 管理端一键清空某激活码已绑定的设备
func (h *Handler) UnbindLabEntitlementDevices(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	id, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id == 0 {
		shared.RespondErrorWithMsg(c, response.CodeBadRequest, "无效的权益 ID", nil)
		return
	}
	if err := h.LabEntitlementService.AdminUnbindDevices(uint(id)); err != nil {
		if errors.Is(err, service.ErrLabEntitlementNotFound) {
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "激活码记录不存在", nil)
			return
		}
		shared.RespondErrorWithMsg(c, response.CodeInternal, "清空绑定设备失败", err)
		return
	}
	response.Success(c, gin.H{"unbound": true})
}

// ResendLabEntitlementEmail 管理端单码重发激活码邮件
func (h *Handler) ResendLabEntitlementEmail(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	id, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id == 0 {
		shared.RespondErrorWithMsg(c, response.CodeBadRequest, "无效的权益 ID", nil)
		return
	}
	var req AdminResendLabEmailRequest
	_ = c.ShouldBindJSON(&req)
	if err := h.LabEntitlementService.AdminResendEmail(uint(id), strings.TrimSpace(req.Email)); err != nil {
		switch {
		case errors.Is(err, service.ErrLabEntitlementNotFound):
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "激活码记录不存在", nil)
		case errors.Is(err, service.ErrLabEntitlementInvalid):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "该记录未绑定有效邮箱，请在弹窗中指定收件邮箱", nil)
		case errors.Is(err, service.ErrLabEmailNotConfigured):
			shared.RespondErrorWithMsg(c, response.CodeInternal, "SMTP 邮件服务未开启，请先在系统设置中配置发信", nil)
		default:
			shared.RespondErrorWithMsg(c, response.CodeInternal, "发送激活码邮件失败", err)
		}
		return
	}
	response.Success(c, gin.H{"sent": true})
}

// GetLabPlanRules 读取实验室 SKU 套餐规则与商城 SKU 上架状态
func (h *Handler) GetLabPlanRules(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	rules, err := h.LabEntitlementService.AdminListPlanRules()
	if err != nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "读取套餐规则失败", err)
		return
	}
	response.Success(c, gin.H{"rules": rules})
}

// UpdateLabPlanRules 保存实验室 SKU 套餐规则
func (h *Handler) UpdateLabPlanRules(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	var req AdminSaveLabPlanRulesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	rules, err := h.LabEntitlementService.AdminSavePlanRules(req.Rules)
	if err != nil {
		if errors.Is(err, service.ErrLabEntitlementInvalid) {
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "套餐规则无效：SKU 编码须以 xiaobei_ 开头且不可重复，日期格式须为 YYYY-MM-DD", nil)
			return
		}
		shared.RespondErrorWithMsg(c, response.CodeInternal, "保存套餐规则失败", err)
		return
	}
	response.Success(c, gin.H{"rules": rules})
}

// GetLabFeatureFlags 读取实验室全局商业功能灰度总控开关
func (h *Handler) GetLabFeatureFlags(c *gin.Context) {
	flags := service.LoadLabFeatureFlagsFromSetting(h.SettingService)
	response.Success(c, flags)
}

// UpdateLabFeatureFlags 更新实验室全局商业功能灰度总控开关
func (h *Handler) UpdateLabFeatureFlags(c *gin.Context) {
	var req service.LabFeatureFlags
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	saved, err := service.SaveLabFeatureFlagsToSetting(h.SettingService, req)
	if err != nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "保存功能灰度开关失败", err)
		return
	}
	response.Success(c, saved)
}

// GetLabTeacherRewardRule 读取教师 72h 班级任务码发券规则（全参数可配置）
func (h *Handler) GetLabTeacherRewardRule(c *gin.Context) {
	rule := service.LoadLabTeacherRewardRuleFromSetting(h.SettingService)
	response.Success(c, rule)
}

// UpdateLabTeacherRewardRule 保存教师 72h 班级任务码发券规则
func (h *Handler) UpdateLabTeacherRewardRule(c *gin.Context) {
	var req service.LabTeacherRewardRule
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	saved, err := service.SaveLabTeacherRewardRuleToSetting(h.SettingService, req)
	if err != nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "保存教师发券规则失败", err)
		return
	}
	response.Success(c, saved)
}

// GetLabTeacherAnnualPassConfig 读取教师省心年卡预埋配置
func (h *Handler) GetLabTeacherAnnualPassConfig(c *gin.Context) {
	cfg := service.LoadLabTeacherAnnualPassConfigFromSetting(h.SettingService)
	response.Success(c, cfg)
}

// UpdateLabTeacherAnnualPassConfig 更新教师省心年卡预埋配置
func (h *Handler) UpdateLabTeacherAnnualPassConfig(c *gin.Context) {
	var req service.LabTeacherAnnualPassConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	saved, err := service.SaveLabTeacherAnnualPassConfigToSetting(h.SettingService, req)
	if err != nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "保存教师年卡配置失败", err)
		return
	}
	response.Success(c, saved)
}

// GetLabPhysicalKitBatches 管理端分页查看实体实验盒一物一码批次
func (h *Handler) GetLabPhysicalKitBatches(c *gin.Context) {
	if h.LabPhysicalKitService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实体实验盒服务未初始化", nil)
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	page, pageSize = shared.NormalizePagination(page, pageSize)
	items, total, err := h.LabPhysicalKitService.AdminListBatches(page, pageSize)
	if err != nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "查询实验盒制码批次失败", err)
		return
	}
	response.SuccessWithPage(c, items, response.BuildPagination(page, pageSize, total))
}

// CreateLabPhysicalKitBatch 管理端批量生成实体实验盒一物一码
func (h *Handler) CreateLabPhysicalKitBatch(c *gin.Context) {
	if h.LabPhysicalKitService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实体实验盒服务未初始化", nil)
		return
	}
	var req service.AdminCreateKitBatchInput
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	item, err := h.LabPhysicalKitService.AdminCreateBatch(req)
	if err != nil {
		if errors.Is(err, service.ErrLabKitInvalid) {
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "批次参数无效：请填写标题，数量 1~5000，有效天数 30~3650", nil)
			return
		}
		shared.RespondErrorWithMsg(c, response.CodeInternal, "批量生成实验盒一物一码失败", err)
		return
	}
	response.Success(c, item)
}

// ExportLabPhysicalKitBatchCSV 导出工厂印刷用一物一码 CSV（UTF-8 BOM + 扫码链接）
func (h *Handler) ExportLabPhysicalKitBatchCSV(c *gin.Context) {
	if h.LabPhysicalKitService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实体实验盒服务未初始化", nil)
		return
	}
	id, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id == 0 {
		shared.RespondErrorWithMsg(c, response.CodeBadRequest, "无效的批次 ID", nil)
		return
	}
	csvBytes, filename, err := h.LabPhysicalKitService.AdminExportBatchCSV(uint(id))
	if err != nil {
		if errors.Is(err, service.ErrLabKitBatchNotFound) {
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "实验盒批次不存在", nil)
			return
		}
		shared.RespondErrorWithMsg(c, response.CodeInternal, "导出实验盒核销码 CSV 失败", err)
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", csvBytes)
}

// VoidLabPhysicalKitBatch 作废指定批次内所有未核销盒码
func (h *Handler) VoidLabPhysicalKitBatch(c *gin.Context) {
	if h.LabPhysicalKitService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实体实验盒服务未初始化", nil)
		return
	}
	id, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id == 0 {
		shared.RespondErrorWithMsg(c, response.CodeBadRequest, "无效的批次 ID", nil)
		return
	}
	if err := h.LabPhysicalKitService.AdminVoidBatch(uint(id)); err != nil {
		if errors.Is(err, service.ErrLabKitBatchNotFound) {
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "实验盒批次不存在", nil)
			return
		}
		shared.RespondErrorWithMsg(c, response.CodeInternal, "作废实验盒批次失败", err)
		return
	}
	response.Success(c, gin.H{"voided": true})
}
