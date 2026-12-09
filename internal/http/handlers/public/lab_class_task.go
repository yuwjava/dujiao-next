package public

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/dujiao-next/internal/http/handlers/shared"
	"github.com/dujiao-next/internal/http/response"
	"github.com/dujiao-next/internal/service"

	"github.com/gin-gonic/gin"
)

// CreateLabClassTaskRequest 教师大屏一键生成 72h 班级免费任务码请求
type CreateLabClassTaskRequest struct {
	LessonID    string `json:"lesson_id" binding:"required"`
	LessonTitle string `json:"lesson_title"`
	ClassLabel  string `json:"class_label"`
	TTLHours    int    `json:"ttl_hours"`
}

// SubmitLabClassTaskRequest 学生匿名学号（1~60）提交请求
type SubmitLabClassTaskRequest struct {
	LessonID       string          `json:"lesson_id"`
	SeatNo         int             `json:"seat_no" binding:"required"`
	CorrectCount   int             `json:"correct_count"`
	TotalQuestions int             `json:"total_questions" binding:"required"`
	Stars          int             `json:"stars"`
	WrongQIDs      []string        `json:"wrong_q_ids"`
	Answered       map[string]bool `json:"answered"`
}

// CreateLabClassTask 创建 72h 班级免费任务码
func (h *Handler) CreateLabClassTask(c *gin.Context) {
	if h.LabClassTaskService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "班级任务服务未初始化", nil)
		return
	}
	var req CreateLabClassTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	resp, err := h.LabClassTaskService.CreateTask(service.CreateLabClassTaskInput{
		LessonID:    strings.TrimSpace(req.LessonID),
		LessonTitle: strings.TrimSpace(req.LessonTitle),
		ClassLabel:  strings.TrimSpace(req.ClassLabel),
		TTLHours:    req.TTLHours,
	})
	if err != nil {
		if errors.Is(err, service.ErrLabClassTaskInvalid) {
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "课程标识无效，无法生成班级任务码", nil)
			return
		}
		shared.RespondErrorWithMsg(c, response.CodeInternal, "生成班级任务码失败，请稍后重试", err)
		return
	}
	response.Success(c, resp)
}

// GetLabClassTaskStatus 查询班级任务码状态（学生端校验是否享有 72h 全免通道）
func (h *Handler) GetLabClassTaskStatus(c *gin.Context) {
	if h.LabClassTaskService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "班级任务服务未初始化", nil)
		return
	}
	code := strings.TrimSpace(c.Param("code"))
	resp, err := h.LabClassTaskService.GetPublicTask(code)
	if err != nil {
		if errors.Is(err, service.ErrLabClassTaskNotFound) {
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "未找到该班级任务码", nil)
			return
		}
		shared.RespondErrorWithMsg(c, response.CodeInternal, "查询班级任务状态失败", err)
		return
	}
	response.Success(c, resp)
}

// SubmitLabClassTaskResult 学生提交匿名学号练习成绩（零 PII）
func (h *Handler) SubmitLabClassTaskResult(c *gin.Context) {
	if h.LabClassTaskService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "班级任务服务未初始化", nil)
		return
	}
	code := strings.TrimSpace(c.Param("code"))
	var req SubmitLabClassTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	resp, err := h.LabClassTaskService.SubmitTask(code, service.SubmitLabClassTaskInput{
		LessonID:       strings.TrimSpace(req.LessonID),
		SeatNo:         req.SeatNo,
		CorrectCount:   req.CorrectCount,
		TotalQuestions: req.TotalQuestions,
		Stars:          req.Stars,
		WrongQIDs:      req.WrongQIDs,
		Answered:       req.Answered,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrLabClassTaskInvalid):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "提交参数有误：学号须在 1~60 之间", nil)
		case errors.Is(err, service.ErrLabClassTaskNotFound):
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "未找到该班级任务码", nil)
		case errors.Is(err, service.ErrLabClassTaskExpired):
			shared.RespondErrorWithMsg(c, response.CodeBadRequest, "该班级 72 小时免费任务已截止", nil)
		default:
			shared.RespondErrorWithMsg(c, response.CodeInternal, "提交完成记录失败，请稍后重试", err)
		}
		return
	}
	response.Success(c, resp)
}

// GetLabClassTaskReport 教师凭 teacher_key 拉取本班完成情况与错题热力榜
func (h *Handler) GetLabClassTaskReport(c *gin.Context) {
	if h.LabClassTaskService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "班级任务服务未初始化", nil)
		return
	}
	code := strings.TrimSpace(c.Param("code"))
	teacherKey := strings.TrimSpace(c.Query("key"))
	if teacherKey == "" {
		teacherKey = strings.TrimSpace(c.GetHeader("X-Teacher-Key"))
	}

	resp, err := h.LabClassTaskService.GetTaskReport(code, teacherKey)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrLabClassTaskNotFound):
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "未找到该班级任务码", nil)
		case errors.Is(err, service.ErrLabClassTaskUnauthorized):
			shared.RespondErrorWithMsg(c, response.CodeForbidden, "查看密钥无效，请从生成任务的设备或专属报告链接打开", nil)
		default:
			shared.RespondErrorWithMsg(c, response.CodeInternal, "拉取班级错题统计失败", err)
		}
		return
	}
	response.Success(c, resp)
}

// ExportLabClassTaskCSV 教师省心年卡能力：导出班级学情评价 CSV（功能关闭时返回 403）
func (h *Handler) ExportLabClassTaskCSV(c *gin.Context) {
	if h.LabClassTaskService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "班级任务服务未初始化", nil)
		return
	}
	code := strings.TrimSpace(c.Param("code"))
	teacherKey := strings.TrimSpace(c.Query("key"))
	if teacherKey == "" {
		teacherKey = strings.TrimSpace(c.GetHeader("X-Teacher-Key"))
	}

	csvBytes, filename, err := h.LabClassTaskService.ExportTaskReportCSV(code, teacherKey)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrLabFeatureDisabled):
			shared.RespondErrorWithMsg(c, response.CodeForbidden, "教师年卡报表导出功能暂未开启", nil)
		case errors.Is(err, service.ErrLabClassTaskNotFound):
			shared.RespondErrorWithMsg(c, response.CodeNotFound, "未找到该班级任务码", nil)
		case errors.Is(err, service.ErrLabClassTaskUnauthorized):
			shared.RespondErrorWithMsg(c, response.CodeForbidden, "查看密钥无效，无法导出班级学情表", nil)
		default:
			shared.RespondErrorWithMsg(c, response.CodeInternal, "导出班级学情 CSV 失败", err)
		}
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", csvBytes)
}
