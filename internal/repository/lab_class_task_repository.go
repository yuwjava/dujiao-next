package repository

import (
	"errors"
	"strings"
	"time"

	"github.com/dujiao-next/internal/models"

	"gorm.io/gorm"
)

// LabClassTaskListFilter 管理端班级任务码分页查询条件
type LabClassTaskListFilter struct {
	Keyword  string
	LessonID string
	Status   string // active | expired | closed
	Page     int
	PageSize int
}

// LabClassTaskRepository 小备实验室班级任务码数据访问接口
type LabClassTaskRepository interface {
	CreateTask(task *models.LabClassTask) error
	FindTaskByCode(code string) (*models.LabClassTask, error)
	UpsertSubmission(sub *models.LabClassTaskSubmission) error
	ListSubmissionsByTaskID(taskID uint) ([]models.LabClassTaskSubmission, error)
	CountSubmissionsByTaskID(taskID uint) (int64, error)
	ListTasksAdmin(filter LabClassTaskListFilter, now time.Time) ([]models.LabClassTask, int64, error)
	ListSubmissionsByTaskIDs(taskIDs []uint) ([]models.LabClassTaskSubmission, error)
	ClaimRewardCoupon(taskID uint, couponCode string, issuedAt time.Time, snapshot models.JSON) (bool, error)
	CountRewardIssuedSince(since time.Time) (int64, error)
}

// GormLabClassTaskRepository GORM 实现
type GormLabClassTaskRepository struct {
	BaseRepository
}

// NewLabClassTaskRepository 创建班级任务仓储
func NewLabClassTaskRepository(db *gorm.DB) *GormLabClassTaskRepository {
	return &GormLabClassTaskRepository{BaseRepository: BaseRepository{db: db}}
}

func (r *GormLabClassTaskRepository) CreateTask(task *models.LabClassTask) error {
	return r.db.Create(task).Error
}

func (r *GormLabClassTaskRepository) FindTaskByCode(code string) (*models.LabClassTask, error) {
	normalized := strings.ToUpper(strings.TrimSpace(code))
	if normalized == "" {
		return nil, nil
	}
	var item models.LabClassTask
	if err := r.db.Where("task_code = ?", normalized).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

func (r *GormLabClassTaskRepository) UpsertSubmission(sub *models.LabClassTaskSubmission) error {
	var existing models.LabClassTaskSubmission
	err := r.db.Where("task_id = ? AND seat_no = ?", sub.TaskID, sub.SeatNo).First(&existing).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if sub.AttemptCount <= 0 {
				sub.AttemptCount = 1
			}
			return r.db.Create(sub).Error
		}
		return err
	}

	existing.CorrectCount = sub.CorrectCount
	existing.TotalQuestions = sub.TotalQuestions
	existing.Stars = sub.Stars
	existing.WrongQIDsJSON = sub.WrongQIDsJSON
	existing.AnsweredJSON = sub.AnsweredJSON
	existing.AttemptCount++
	existing.SubmittedAt = sub.SubmittedAt
	existing.UpdatedAt = sub.UpdatedAt
	if err := r.db.Save(&existing).Error; err != nil {
		return err
	}
	*sub = existing
	return nil
}

func (r *GormLabClassTaskRepository) ListSubmissionsByTaskID(taskID uint) ([]models.LabClassTaskSubmission, error) {
	var list []models.LabClassTaskSubmission
	if err := r.db.Where("task_id = ?", taskID).Order("seat_no ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

func (r *GormLabClassTaskRepository) CountSubmissionsByTaskID(taskID uint) (int64, error) {
	var count int64
	if err := r.db.Model(&models.LabClassTaskSubmission{}).Where("task_id = ?", taskID).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func (r *GormLabClassTaskRepository) ListTasksAdmin(filter LabClassTaskListFilter, now time.Time) ([]models.LabClassTask, int64, error) {
	query := r.db.Model(&models.LabClassTask{})

	if kw := strings.TrimSpace(filter.Keyword); kw != "" {
		like := "%" + kw + "%"
		query = query.Where(
			"task_code LIKE ? OR class_label LIKE ? OR lesson_id LIKE ? OR lesson_title LIKE ?",
			strings.ToUpper(like), like, like, like,
		)
	}
	if lessonID := strings.TrimSpace(filter.LessonID); lessonID != "" {
		query = query.Where("lesson_id = ?", lessonID)
	}
	switch strings.ToLower(strings.TrimSpace(filter.Status)) {
	case "active":
		query = query.Where("status = ? AND expires_at > ?", models.LabClassTaskStatusActive, now.UTC())
	case "expired":
		query = query.Where("status = ? AND expires_at <= ?", models.LabClassTaskStatusActive, now.UTC())
	case "closed":
		query = query.Where("status = ?", models.LabClassTaskStatusClosed)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	page := filter.Page
	if page <= 0 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}

	var items []models.LabClassTask
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (r *GormLabClassTaskRepository) ListSubmissionsByTaskIDs(taskIDs []uint) ([]models.LabClassTaskSubmission, error) {
	if len(taskIDs) == 0 {
		return []models.LabClassTaskSubmission{}, nil
	}
	var list []models.LabClassTaskSubmission
	if err := r.db.Where("task_id IN ?", taskIDs).Order("task_id ASC, seat_no ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

// ClaimRewardCoupon 原子绑定已生成的教师奖励优惠码（防止并发重复发券）
func (r *GormLabClassTaskRepository) ClaimRewardCoupon(taskID uint, couponCode string, issuedAt time.Time, snapshot models.JSON) (bool, error) {
	tx := r.db.Model(&models.LabClassTask{}).
		Where("id = ? AND (reward_coupon_code = '' OR reward_coupon_code IS NULL)", taskID).
		Updates(map[string]interface{}{
			"reward_coupon_code":   couponCode,
			"reward_issued_at":     issuedAt.UTC(),
			"reward_snapshot_json": snapshot,
			"updated_at":           issuedAt.UTC(),
		})
	if tx.Error != nil {
		return false, tx.Error
	}
	return tx.RowsAffected > 0, nil
}

// CountRewardIssuedSince 统计指定时间点之后全站已发放的教师奖励券数量（防刷上限）
func (r *GormLabClassTaskRepository) CountRewardIssuedSince(since time.Time) (int64, error) {
	var count int64
	if err := r.db.Model(&models.LabClassTask{}).
		Where("reward_coupon_code <> '' AND reward_issued_at >= ?", since.UTC()).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}
