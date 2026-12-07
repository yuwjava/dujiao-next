package public

import (
	"errors"
	"strings"

	"github.com/dujiao-next/internal/http/handlers/shared"
	"github.com/dujiao-next/internal/http/response"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/service"

	"github.com/gin-gonic/gin"
)

// LabRedeemRequest 小备科学实验室激活或找回权益请求
type LabRedeemRequest struct {
	Code          string `json:"code"`
	OrderNo       string `json:"order_no"`
	GuestEmail    string `json:"guest_email"`
	OrderPassword string `json:"order_password"`
	DeviceID      string `json:"device_id" binding:"required"`
}

// LabProgressUpdateRequest 学生进度云同步请求
type LabProgressUpdateRequest struct {
	Progress models.JSON `json:"progress" binding:"required"`
}

// GetLabConfig 获取小备科学实验室冲刺包商品 ID、可用游客支付渠道及验证码开关
func (h *Handler) GetLabConfig(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	cfg, err := h.LabEntitlementService.GetPublicConfig()
	if err != nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "获取实验室配置失败", err)
		return
	}
	response.Success(c, cfg)
}

// RedeemLabEntitlement 凭激活码或已支付游客订单号激活会员并绑定设备
func (h *Handler) RedeemLabEntitlement(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	var req LabRedeemRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}

	resp, err := h.LabEntitlementService.Redeem(service.LabRedeemInput{
		Code:          strings.TrimSpace(req.Code),
		OrderNo:       strings.TrimSpace(req.OrderNo),
		GuestEmail:    strings.TrimSpace(req.GuestEmail),
		OrderPassword: strings.TrimSpace(req.OrderPassword),
		DeviceID:      strings.TrimSpace(req.DeviceID),
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrLabEntitlementInvalid):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "请填写有效的激活码或订单信息", nil)
		case errors.Is(err, service.ErrLabEntitlementNotFound):
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "未找到对应的激活码或订单，请检查是否输入有误", nil)
		case errors.Is(err, service.ErrLabOrderNotPaid):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "该订单尚未完成支付，请完成付款后再试", nil)
		case errors.Is(err, service.ErrLabEntitlementExpired):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "该会员激活码已过期", nil)
		case errors.Is(err, service.ErrLabEntitlementRevoked):
			shared.RespondErrorWithMsg(c, response.CodeForbidden, "该会员权益已被停用，请联系客服处理", nil)
		default:
			shared.RespondErrorWithMsg(c, response.CodeInternal, "会员激活失败，请稍后重试", err)
		}
		return
	}

	response.Success(c, resp)
}

// GetLabEntitlementStatus 校验 X-Lab-Token 并返回会员状态与云端进度
func (h *Handler) GetLabEntitlementStatus(c *gin.Context) {
	if h.LabEntitlementService == nil {
		response.Success(c, &service.LabEntitlementResp{Active: false})
		return
	}
	token := strings.TrimSpace(c.GetHeader("X-Lab-Token"))
	resp, err := h.LabEntitlementService.GetStatus(token)
	if err != nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "查询会员状态失败", err)
		return
	}
	response.Success(c, resp)
}

// UpdateLabProgress 将孩子闯关进度同步至云端（限 16KB）
func (h *Handler) UpdateLabProgress(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	token := strings.TrimSpace(c.GetHeader("X-Lab-Token"))
	var req LabProgressUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}

	updatedAt, err := h.LabEntitlementService.UpdateProgress(token, req.Progress)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrLabTokenInvalid),
			errors.Is(err, service.ErrLabEntitlementExpired),
			errors.Is(err, service.ErrLabEntitlementRevoked):
			shared.RespondErrorWithMsg(c, response.CodeUnauthorized, "会员凭证无效或已失效，请重新激活", nil)
		case errors.Is(err, service.ErrLabProgressTooLarge):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "进度数据超出 16KB 上限", nil)
		case errors.Is(err, service.ErrLabProgressInvalid):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "进度数据格式无效", nil)
		default:
			shared.RespondErrorWithMsg(c, response.CodeInternal, "同步学习进度失败", err)
		}
		return
	}

	response.Success(c, gin.H{
		"updated_at": updatedAt,
	})
}
