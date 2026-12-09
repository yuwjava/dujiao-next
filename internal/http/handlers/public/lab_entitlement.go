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
	WxOpenID      string `json:"wx_openid"`
	WxTS          string `json:"wx_ts"`
	WxSig         string `json:"wx_sig"`
}

// LabWechatRecoverRequest 微信一键找回会员请求
type LabWechatRecoverRequest struct {
	WxOpenID string `json:"wx_openid" binding:"required"`
	WxTS     string `json:"wx_ts" binding:"required"`
	WxSig    string `json:"wx_sig" binding:"required"`
	DeviceID string `json:"device_id" binding:"required"`
}

// LabResendEmailRequest 按下单邮箱重发激活码请求
type LabResendEmailRequest struct {
	Email string `json:"email" binding:"required"`
}

// LabProgressUpdateRequest 学生进度云同步请求
type LabProgressUpdateRequest struct {
	Progress models.JSON `json:"progress" binding:"required"`
}

// GetLabConfig 获取小备科学实验室多档套餐配置、可用游客支付渠道及验证码开关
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

// RedeemLabEntitlement 凭激活码或已支付游客订单（邮箱 + 订单号，可选密码）激活会员并绑定设备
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
		WxOpenID:      strings.TrimSpace(req.WxOpenID),
		WxTS:          strings.TrimSpace(req.WxTS),
		WxSig:         strings.TrimSpace(req.WxSig),
	})
	if err != nil {
		respondLabEntitlementError(c, err, "会员激活失败，请稍后重试")
		return
	}

	response.Success(c, resp)
}

// RecoverLabByWechat 微信内一键静默找回已绑定的有效会员
func (h *Handler) RecoverLabByWechat(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	var req LabWechatRecoverRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}

	resp, err := h.LabEntitlementService.RecoverByWechat(
		strings.TrimSpace(req.WxOpenID),
		strings.TrimSpace(req.WxTS),
		strings.TrimSpace(req.WxSig),
		strings.TrimSpace(req.DeviceID),
	)
	if err != nil {
		if errors.Is(err, service.ErrLabWechatProofInvalid) {
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "微信授权已过期，请点击按钮重新静默授权", nil)
			return
		}
		if errors.Is(err, service.ErrLabEntitlementNotFound) {
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "当前微信号暂未绑定有效会员，请尝试邮箱找回或输入激活码", nil)
			return
		}
		respondLabEntitlementError(c, err, "微信找回失败，请稍后重试")
		return
	}
	response.Success(c, resp)
}

// ResendLabActivationEmail 按购买邮箱重发名下有效激活码邮件
func (h *Handler) ResendLabActivationEmail(c *gin.Context) {
	if h.LabEntitlementService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实验会员服务未初始化", nil)
		return
	}
	var req LabResendEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}

	count, err := h.LabEntitlementService.ResendEmailByAddress(strings.TrimSpace(req.Email))
	if err != nil {
		switch {
		case errors.Is(err, service.ErrLabEntitlementInvalid):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "请输入正确的下单邮箱地址", nil)
		case errors.Is(err, service.ErrLabEntitlementNotFound):
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "未找到该邮箱关联的有效激活码，请核对下单时填写的邮箱", nil)
		case errors.Is(err, service.ErrLabEmailNotConfigured):
			shared.RespondErrorWithMsg(c, response.CodeInternal, "站点发信服务未启用，请联系客服协助找回", nil)
		default:
			shared.RespondErrorWithMsg(c, response.CodeInternal, "激活码邮件发送失败，请稍后重试或联系客服", err)
		}
		return
	}

	response.Success(c, gin.H{
		"sent":  true,
		"count": count,
	})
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

func respondLabEntitlementError(c *gin.Context, err error, fallbackMsg string) {
	switch {
	case errors.Is(err, service.ErrLabEntitlementInvalid):
		shared.RespondErrorWithMsg(c, response.CodeBadRequest, "请填写有效的激活码或邮箱与订单号", nil)
	case errors.Is(err, service.ErrLabEntitlementNotFound):
		shared.RespondErrorWithMsg(c, response.CodeNotFound, "未找到对应的激活码或已支付订单，请检查是否输入有误", nil)
	case errors.Is(err, service.ErrLabOrderNotPaid):
		shared.RespondErrorWithMsg(c, response.CodeBadRequest, "该订单尚未完成支付，请完成付款后再试", nil)
	case errors.Is(err, service.ErrLabEntitlementExpired):
		shared.RespondErrorWithMsg(c, response.CodeBadRequest, "该会员激活码已过期", nil)
	case errors.Is(err, service.ErrLabEntitlementRevoked):
		shared.RespondErrorWithMsg(c, response.CodeForbidden, "该会员权益已被停用，请联系客服处理", nil)
	case errors.Is(err, service.ErrLabFeatureDisabled):
		shared.RespondErrorWithMsg(c, response.CodeForbidden, "该授权入口暂未开放", nil)
	default:
		shared.RespondErrorWithMsg(c, response.CodeInternal, fallbackMsg, err)
	}
}

// LabPhysicalKitRedeemRequest 实体实验盒一物一码扫码核销请求
type LabPhysicalKitRedeemRequest struct {
	Code     string `json:"code" binding:"required"`
	DeviceID string `json:"device_id" binding:"required"`
	WxOpenID string `json:"wx_openid"`
	WxTS     string `json:"wx_ts"`
	WxSig    string `json:"wx_sig"`
}

// RedeemLabPhysicalKit 实体同步实验盒一物一码激活会员（受 physical_kit_redeem_enabled 总控开关约束）
func (h *Handler) RedeemLabPhysicalKit(c *gin.Context) {
	if h.LabPhysicalKitService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "实体实验盒核销服务未初始化", nil)
		return
	}
	var req LabPhysicalKitRedeemRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	resp, err := h.LabPhysicalKitService.RedeemKitCode(service.RedeemLabPhysicalKitInput{
		Code:     strings.TrimSpace(req.Code),
		DeviceID: strings.TrimSpace(req.DeviceID),
		WxOpenID: strings.TrimSpace(req.WxOpenID),
		WxTS:     strings.TrimSpace(req.WxTS),
		WxSig:    strings.TrimSpace(req.WxSig),
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrLabFeatureDisabled):
			shared.RespondErrorWithMsg(c, response.CodeForbidden, "实体实验盒核销入口暂未开放", nil)
		case errors.Is(err, service.ErrLabKitInvalid):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "核销码或设备参数无效", nil)
		case errors.Is(err, service.ErrLabKitCodeNotFound):
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "未找到该实验盒核销码，请检查是否输入有误", nil)
		case errors.Is(err, service.ErrLabKitCodeAlreadyUsed):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "该实验盒核销码已被激活使用", nil)
		case errors.Is(err, service.ErrLabKitCodeVoid):
			shared.RespondErrorWithMsg(c, response.CodeForbidden, "该批次实验盒核销码已作废", nil)
		default:
			shared.RespondErrorWithMsg(c, response.CodeInternal, "核销实验盒激活码失败，请稍后重试", err)
		}
		return
	}
	response.Success(c, resp)
}
