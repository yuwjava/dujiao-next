package models

import "time"

const (
	LabClassTaskStatusActive = "active"
	LabClassTaskStatusClosed = "closed"
)

// LabClassTask 教师发布的 72 小时限时班级免费复习任务（合规 B2T2C 通道）
type LabClassTask struct {
	ID             uint      `gorm:"primarykey" json:"id"`
	TaskCode       string    `gorm:"uniqueIndex;size:16;not null" json:"task_code"`
	TeacherKeyHash string    `gorm:"size:64;not null" json:"-"`
	LessonID       string    `gorm:"index;size:64;not null" json:"lesson_id"`
	LessonTitle    string    `gorm:"size:128;not null;default:''" json:"lesson_title"`
	ClassLabel     string    `gorm:"size:64;not null;default:''" json:"class_label"`
	TeacherUserID      *uint      `gorm:"index" json:"teacher_user_id,omitempty"` // 预留：后续对接商城教师课件积分
	ExpiresAt          time.Time  `gorm:"index;not null" json:"expires_at"`
	Status             string     `gorm:"size:16;not null;default:'active';index" json:"status"` // active | closed
	RewardCouponCode   string     `gorm:"size:32;not null;default:'';index" json:"reward_coupon_code,omitempty"`
	RewardIssuedAt     *time.Time `gorm:"index" json:"reward_issued_at,omitempty"`
	RewardSnapshotJSON JSON       `gorm:"type:json" json:"reward_snapshot,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

// TableName 指定表名
func (LabClassTask) TableName() string {
	return "lab_class_tasks"
}

// LabClassTaskSubmission 学生匿名学号（1~60）完成记录（严禁采集姓名/手机号等 PII）
type LabClassTaskSubmission struct {
	ID             uint      `gorm:"primarykey" json:"id"`
	TaskID         uint      `gorm:"uniqueIndex:idx_lab_task_seat;not null" json:"task_id"`
	SeatNo         int       `gorm:"uniqueIndex:idx_lab_task_seat;not null" json:"seat_no"`
	CorrectCount   int       `gorm:"not null;default:0" json:"correct_count"`
	TotalQuestions int       `gorm:"not null;default:0" json:"total_questions"`
	Stars          int       `gorm:"not null;default:1" json:"stars"`
	WrongQIDsJSON  JSON      `gorm:"type:json" json:"wrong_q_ids"`
	AnsweredJSON   JSON      `gorm:"type:json" json:"answered"`
	AttemptCount   int       `gorm:"not null;default:1" json:"attempt_count"`
	SubmittedAt    time.Time `gorm:"index;not null" json:"submitted_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// TableName 指定表名
func (LabClassTaskSubmission) TableName() string {
	return "lab_class_task_submissions"
}
