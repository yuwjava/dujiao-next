package admin

import (
	"strconv"
	"strings"

	"github.com/dujiao-next/internal/http/handlers/shared"
	"github.com/dujiao-next/internal/http/response"
	"github.com/dujiao-next/internal/repository"

	"github.com/gin-gonic/gin"
)

// GetLabClassTasks 管理端只读分页查询班级任务码统计表
func (h *Handler) GetLabClassTasks(c *gin.Context) {
	if h.LabClassTaskService == nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "班级任务服务未初始化", nil)
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	page, pageSize = shared.NormalizePagination(page, pageSize)

	items, total, err := h.LabClassTaskService.AdminListTasks(repository.LabClassTaskListFilter{
		Keyword:  strings.TrimSpace(c.Query("keyword")),
		LessonID: strings.TrimSpace(c.Query("lesson_id")),
		Status:   strings.TrimSpace(c.Query("status")),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		shared.RespondErrorWithMsg(c, response.CodeInternal, "查询班级任务码统计失败", err)
		return
	}
	response.SuccessWithPage(c, items, response.BuildPagination(page, pageSize, total))
}
