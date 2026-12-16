package request

import (
	"encoding/json"
	"time"
)

// -----------------------------------------------------------
// 招新换届
var shanghaiLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

type CreateTermReq struct {
	Year        uint64     `json:"year" binding:"required"`
	Type        string     `json:"type" binding:"required"`
	Title       string     `json:"title" binding:"required"`
	EditPeriod  TimePeriod `json:"edit_period" binding:"required"`
	QueryPeriod TimePeriod `json:"query_period" binding:"required"`
}
type UpdateTermReq struct {
	TermID      uint64     `json:"term_id" binding:"required"`
	Title       string     `json:"title" binding:"required"`
	EditPeriod  TimePeriod `json:"edit_period" binding:"required"`
	QueryPeriod TimePeriod `json:"query_period" binding:"required"`
}

// DeleteTermReq 删除业务周期。
type DeleteTermReq struct {
	TermID uint64 `json:"term_id" binding:"required"`
}

type TimePeriod struct {
	StartAt time.Time `json:"start_at" binding:"required"`
	EndAt   time.Time `json:"end_at" binding:"required"`
}

func (t *TimePeriod) UnmarshalJSON(data []byte) error {
	type Alias struct {
		StartAt string `json:"start_at"`
		EndAt   string `json:"end_at"`
	}

	var v Alias
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}

	start, err := time.ParseInLocation("2006-01-02", v.StartAt, shanghaiLocation)
	if err != nil {
		return err
	}

	end, err := time.ParseInLocation("2006-01-02", v.EndAt, shanghaiLocation)
	if err != nil {
		return err
	}

	t.StartAt = start
	t.EndAt = end.Add(23*time.Hour + 59*time.Minute + 59*time.Second)

	return nil
}

type GetTermListReq struct {
	Year uint64 `form:"year"`
	Type string `form:"type"`
}

// TermPeriodResp 业务周期返回的时间区间。
type TermPeriodResp struct {
	StartAt string `json:"start_at"`
	EndAt   string `json:"end_at"`
}

// TermListResp 业务周期列表项返回结构。
type TermListResp struct {
	ID             uint64         `json:"id"`
	Year           uint64         `json:"year"`
	Type           string         `json:"type"`
	Title          string         `json:"title"`
	EditPeriod     TermPeriodResp `json:"edit_period"`
	QueryPeriod    TermPeriodResp `json:"query_period"`
	IsExecuted     bool           `json:"is_executed"`
	ExecuteAfterAt time.Time      `json:"execute_after_at"`
	ExecutedAt     *time.Time     `json:"executed_at"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// --------------------------------------------------
// 申请表

type OrganizationRole struct {
	DepartmentID uint64 `gorm:"default:0" json:"department_id"` // 部门ID
	RoleID       uint64 `gorm:"default:0" json:"role_id"`       // 职位/角色ID
}
type CreateApplicationReq struct {
	TermID          uint64           `json:"term_id" binding:"required"`
	College         string           `json:"college" binding:"required"`
	MajorClass      string           `json:"major_class" binding:"required"`
	Gender          string           `json:"gender" binding:"required"`
	Avatar          string           `json:"avatar"`
	Phone           string           `json:"phone" binding:"required"`
	QQ              string           `json:"qq" binding:"required"`
	PoliticalStatus string           `json:"political_status" binding:"required"`
	BirthDate       string           `json:"birth_date" binding:"required"`
	FirstChoice     OrganizationRole `json:"first_choice" binding:"required"`
	SecondChoice    OrganizationRole `json:"second_choice" binding:"required"`
	AllowAdjust     *bool            `json:"allow_adjust" binding:"required"`
	Resume          string           `json:"resume" binding:"required"`
	Reason          string           `json:"reason" binding:"required"`
}
type GetApplicationDepartmentReq struct {
	RoleID uint64 `form:"role_id"`
}
type GetApplicationRoleReq struct {
	DepartmentID uint64 `form:"department_id"`
}

type UpdateApplicationReq struct {
	College         string           `json:"college" binding:"required"`
	MajorClass      string           `json:"major_class" binding:"required"`
	Gender          string           `json:"gender" binding:"required"`
	Avatar          string           `json:"avatar"`
	Phone           string           `json:"phone" binding:"required"`
	QQ              string           `json:"qq" binding:"required"`
	PoliticalStatus string           `json:"political_status" binding:"required"`
	BirthDate       string           `json:"birth_date" binding:"required"`
	FirstChoice     OrganizationRole `json:"first_choice" binding:"required"`
	SecondChoice    OrganizationRole `json:"second_choice" binding:"required"`
	AllowAdjust     *bool            `json:"allow_adjust" binding:"required"`
	Resume          string           `json:"resume" binding:"required"`
	Reason          string           `json:"reason" binding:"required"`
}

type DeleteApplicationReq struct {
	ApplicationID uint64 `json:"application_id" binding:"required"`
}

//------------------------------
//面试官

type CreateInterviewer struct {
	TermID       uint64        `json:"term_id" binding:"required"`
	Interviewers []Interviewer `json:"interviewers" binding:"required"`
}

type UpdateInterviewer struct {
	InterviewerID uint64 `json:"interviewer_id" binding:"required"`
	Remark        string `json:"remark"  binding:"required"`
}

// DeleteInterviewer 删除面试官。
type DeleteInterviewer struct {
	InterviewerID uint64 `json:"interviewer_id" binding:"required"`
}
type Interviewer struct {
	UserID uint64 `json:"user_id" binding:"required"`
	Remark string `json:"remark" binding:"required"`
}

type GetInterviewerListReq struct {
	TermID uint64 `form:"term_id"`
}

type GetApplicationListReq struct {
	TermID       uint64 `form:"term_id" binding:"required"`
	DepartmentID uint64 `form:"department_id"`
	Name         string `form:"name"`
	HasResult    *bool  `form:"-"`
}

//面试结果

type CreateInterviewResultReq struct {
	ApplicationID      uint64 `json:"application_id" binding:"required"`
	Decision           string `json:"decision" binding:"required"`
	ResultDepartmentID uint64 `json:"result_department_id"`
	ResultRoleID       uint64 `json:"result_role_id"`
	Remark             string `json:"remark"`
}
type UpdateInterviewResultReq struct {
	ApplicationID      uint64 `json:"application_id" binding:"required"`
	Decision           string `json:"decision" binding:"required"`
	ResultDepartmentID uint64 `json:"result_department_id"`
	ResultRoleID       uint64 `json:"result_role_id"`
	Remark             string `json:"remark"`
}

type DeleteInterviewResultReq struct {
	ApplicationID uint64 `json:"application_id" binding:"required"`
}

type GetInterviewResultListReq struct {
	TermID uint64 `form:"term_id"`
}

type ExportInterviewResultReq struct {
	TermID       uint64 `form:"term_id"`
	DepartmentID uint64 `form:"department_id"`
	Fields       string `form:"fields"`
	HasResult    *bool  `form:"-"`
}

type ExportFieldDef struct {
	Index uint8  `json:"index"`
	Bit   uint8  `json:"-"`
	Mask  uint64 `json:"-"`
	Key   string `json:"-"`
	Label string `json:"label"`
}

type ExportFieldsResp struct {
	TotalFields int              `json:"total_fields"`
	AllBits     string           `json:"all_bits"`
	Fields      []ExportFieldDef `json:"fields"`
}

const (
	ExportFieldBitTermTitle uint8 = iota
	ExportFieldBitType
	ExportFieldBitStudentID
	ExportFieldBitName
	ExportFieldBitGender
	ExportFieldBitCollege
	ExportFieldBitMajorClass
	ExportFieldBitPoliticalStatus
	ExportFieldBitBirthDate
	ExportFieldBitPhone
	ExportFieldBitQQ
	ExportFieldBitFirstDepartment
	ExportFieldBitFirstRole
	ExportFieldBitSecondDepartment
	ExportFieldBitSecondRole
	ExportFieldBitDecision
	ExportFieldBitResultDepartment
	ExportFieldBitResultRole
	ExportFieldBitOperatorName
	ExportFieldBitDecisionRemark
	ExportFieldBitCreatedAt
	ExportFieldBitUpdatedAt
)

const ExportFieldAllMask uint64 = (uint64(1) << 22) - 1
