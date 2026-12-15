package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"suseoaa/internal/model"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 仅当键的值与传入的 token 一致时才删除，防止超时误删他人后置标记
var releaseCooldownScript = redis.NewScript(`
if redis.call("get", KEYS[1]) == ARGV[1] then
    return redis.call("del", KEYS[1])
else
    return 0
end
`)

var verifyAndConsumeCodeScript = redis.NewScript(`
    local expected = redis.call("GET", KEYS[1])
    if not expected then
        return 0
    end

    if expected == ARGV[1] then
        redis.call("DEL", KEYS[1], KEYS[2])
        return 1
    end

    local fails = redis.call("INCR", KEYS[2])
    if fails == 1 or redis.call("PTTL", KEYS[2]) < 0 then
        local pttl = redis.call("PTTL", KEYS[1])
        if pttl > 0 then
            redis.call("PEXPIRE", KEYS[2], pttl)
        end
    end

    local maxFails = tonumber(ARGV[2])
    if maxFails and fails >= maxFails then
        redis.call("DEL", KEYS[1], KEYS[2])
        return -2
    end

    return -1
    `)

const defaultRefreshDays uint = 15

type cachedRefreshToken struct {
	UserID    uint64    `json:"user_id"`
	Device    string    `json:"device"`
	UpdatedAt time.Time `json:"updated_at"`
}
type UserRepository struct {
	DB          *gorm.DB
	Rdb         *redis.Client
	RefreshDays uint
}

func refreshTokenKey(token string) string {
	return fmt.Sprintf("refresh_token:%s", token)
}

func (u *UserRepository) refreshTTL() time.Duration {
	if u.RefreshDays > 0 {
		return time.Duration(u.RefreshDays) * 24 * time.Hour
	}
	return time.Duration(defaultRefreshDays) * 24 * time.Hour
}

func NewUserRepository(db *gorm.DB, rdb *redis.Client, refreshDays ...uint) *UserRepository {
	days := defaultRefreshDays
	if len(refreshDays) > 0 && refreshDays[0] > 0 {
		days = refreshDays[0]
	}
	return &UserRepository{
		DB:          db,
		Rdb:         rdb,
		RefreshDays: days,
	}
}

func (u *UserRepository) CreateUser(ctx context.Context, user model.User) error {
	if err := u.DB.WithContext(ctx).Create(&user).Error; err != nil {
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
			return errors.New("学号、邮箱或用户名已被占用")
		}
		return err
	}
	return nil
}

func (u *UserRepository) FindUserByAccount(ctx context.Context, message string) (model.User, error) {
	var user model.User
	err := u.DB.WithContext(ctx).Model(&model.User{}).Where("username = ? or email = ? or student_id = ? ", message, message, message).First(&user).Error
	return user, err
}

func (u *UserRepository) CheckExist(ctx context.Context, studentId string, email string, username string) error {
	var num int64
	err := u.DB.WithContext(ctx).Model(&model.User{}).
		Where("email = ? OR student_id = ? OR username = ?", email, studentId, username).
		Count(&num).Error
	if err != nil {
		return errors.New("检查用户唯一性失败: " + err.Error())
	}
	if num > 0 {
		return errors.New("学号、邮箱或用户名已被占用")
	}
	return nil
}

func (u *UserRepository) FindUserById(ctx context.Context, id uint64) (model.User, error) {
	var user model.User
	err := u.DB.WithContext(ctx).Where("id = ?", id).First(&user).Error
	return user, err
}

func (u *UserRepository) ResetPassword(ctx context.Context, id uint64, password string) error {
	err := u.DB.WithContext(ctx).Model(&model.User{}).Where("id = ?", id).Update("password", password).Error
	if err != nil {
		return errors.New("更新失败")
	}
	return nil
}

func (u *UserRepository) UpdateUser(ctx context.Context, id uint64, username string, email string, avatar string, grade uint) error {
	updateData := map[string]any{
		"username": username,
		"email":    email,
		"avatar":   avatar,
	}
	if grade != 0 {
		updateData["grade"] = grade
	}
	err := u.DB.WithContext(ctx).Model(&model.User{}).Where("id = ?", id).Updates(updateData).Error
	if err != nil {
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
			return errors.New("邮箱或用户名已被占用")
		}
		return errors.New("更新失败")
	}
	return nil
}

func (u *UserRepository) GetUserInfoById(ctx context.Context, id uint64) (model.UserInfo, error) {
	var user model.User
	var info model.UserInfo
	err := u.DB.WithContext(ctx).Preload("Department").Preload("Role").First(&user, id).Error
	if err != nil {
		return info, err
	}
	if user.Role != nil {
		info.Role = user.Role.Name
		info.RoleLevel = user.Role.Level
	}
	if user.Department != nil {
		info.Department = user.Department.Name
	}
	info.UserID = id
	info.Email = user.Email
	info.Username = user.Username
	info.Name = user.Name
	info.StudentID = user.StudentID
	info.Avatar.URI = user.Avatar
	info.Grade = user.Grade
	info.IsGraduated = user.IsGraduated
	now := time.Now()
	if user.ScheduledDeleteAt != nil && now.Before(*user.ScheduledDeleteAt) {
		info.ScheduledDeleteAt = user.ScheduledDeleteAt.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04:05")
		info.IsDeleting = true
	}
	if !user.IsGraduated {
		var interviewerCount int64
		_ = u.DB.WithContext(ctx).Model(&model.Interviewer{}).Where("user_id = ?", id).Count(&interviewerCount).Error
		info.IsInterviewer = interviewerCount > 0 || (user.Role != nil && user.Role.Level >= 80)
	}
	return info, nil
}

func (u *UserRepository) IsInterviewer(ctx context.Context, userID uint64) (bool, error) {
	var count int64
	err := u.DB.WithContext(ctx).Model(&model.Interviewer{}).Where("user_id = ?", userID).Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (u *UserRepository) GetRoleLevelAndDepartment(ctx context.Context, id uint64) (uint64, string, error) {
	var user model.User
	err := u.DB.WithContext(ctx).Preload("Department").Preload("Role").Where("id = ?", id).First(&user).Error
	if err != nil {
		return 0, "", err
	}
	if user.Role == nil {
		return 0, "", errors.New("角色不存在")
	}
	deptName := ""
	if user.Department != nil {
		deptName = user.Department.Name
	}
	return user.Role.Level, deptName, nil
}

func (u *UserRepository) GetActiveRoleLevelAndDepartment(ctx context.Context, id uint64) (uint64, string, error) {
	var user model.User
	err := u.DB.WithContext(ctx).Preload("Department").Preload("Role").Where("id = ?", id).First(&user).Error
	if err != nil {
		return 0, "", err
	}
	if user.Role == nil {
		return 0, "", errors.New("角色不存在")
	}
	if !user.Role.IsActive {
		return 0, "", errors.New("职位已停用")
	}
	if user.Department == nil {
		return 0, "", errors.New("部门不存在")
	}
	if !user.Department.IsActive {
		return 0, "", errors.New("部门已停用")
	}
	return user.Role.Level, user.Department.Name, nil
}

func (u *UserRepository) GetDepartmentIDAndRoleIDByID(ctx context.Context, id uint64) (uint64, uint64, error) {
	var user model.User
	err := u.DB.WithContext(ctx).Preload("Department").Preload("Role").First(&user, id).Error
	if err != nil {
		return 0, 0, err
	}
	if user.Role == nil {
		return 0, 0, errors.New("职位不存在")
	}
	if !user.Role.IsActive {
		return 0, 0, errors.New("职位已停用")
	}
	if user.Department == nil {
		return 0, 0, errors.New("部门不存在")
	}
	if !user.Department.IsActive {
		return 0, 0, errors.New("部门已停用")
	}
	return user.Department.ID, user.Role.ID, nil
}

func (u *UserRepository) SaveRefreshToken(ctx context.Context, id uint64, device string, token string) error {
	ttl := u.refreshTTL()

	var existing model.RefreshToken
	oldToken := ""
	if err := u.DB.WithContext(ctx).
		Select("token").
		Where("user_id = ? AND device = ?", id, device).
		First(&existing).Error; err == nil {
		oldToken = existing.Token
	}
	now := time.Now()
	res := model.RefreshToken{
		UserID:    id,
		Device:    device,
		Token:     token,
		UpdatedAt: now,
	}
	if err := u.DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "device"}},
		DoUpdates: clause.AssignmentColumns([]string{"token", "updated_at"}),
	}).Create(&res).Error; err != nil {
		return errors.New("更新 refresh 表失败")
	}

	data, err := json.Marshal(cachedRefreshToken{
		UserID:    id,
		Device:    device,
		UpdatedAt: now,
	})
	if err != nil {
		slog.WarnContext(ctx, "序列化 refresh_token缓存失败", "user_id", id, "err", err)
		return nil
	}
	pipe := u.Rdb.Pipeline()
	if oldToken != "" && oldToken != token {
		pipe.Del(ctx, refreshTokenKey(oldToken))
	}
	pipe.Del(ctx, fmt.Sprintf("%d-%s", id, device))
	pipe.Set(ctx, refreshTokenKey(token), data, ttl)

	if _, err := pipe.Exec(ctx); err != nil {
		slog.WarnContext(ctx, "写入 refresh_token 缓存失败", "user_id", id, "device", device, "err", err)
	}
	return nil
}

func (u *UserRepository) DeleteRefreshToken(ctx context.Context, id uint64, device string) error {
	var existing model.RefreshToken
	oldToken := ""
	if err := u.DB.WithContext(ctx).
		Select("token").
		Where("user_id = ? AND device = ? ", id, device).
		First(&existing).Error; err == nil {
		oldToken = existing.Token
	}
	if err := u.DB.WithContext(ctx).
		Where("user_id = ? AND device = ?", id, device).
		Delete(&model.RefreshToken{}).Error; err != nil {
		return errors.New("refresh表删除失败")
	}
	keys := []string{fmt.Sprintf("%d-%s", id, device)}
	if oldToken != "" {
		keys = append(keys, refreshTokenKey(oldToken))
	}
	if err := u.Rdb.Del(ctx, keys...).Err(); err != nil {
		slog.WarnContext(ctx, "删除 refresh_token 缓存失败", "user_id", id, "device", device, "err", err)
	}
	return nil
}

func (u *UserRepository) GetRefreshTokenByToken(ctx context.Context, token string) (*model.RefreshToken, error) {
	if token == "" {
		return nil, errors.New("refresh_token不存在或者过期")
	}
	ttl := u.refreshTTL()
	key := refreshTokenKey(token)

	cachedBytes, err := u.Rdb.Get(ctx, key).Bytes()
	if err == nil {
		var cached cachedRefreshToken
		var unmarshalErr error
		if unmarshalErr = json.Unmarshal(cachedBytes, &cached); unmarshalErr == nil {
			if time.Until(cached.UpdatedAt.Add(ttl)) > 0 {
				return &model.RefreshToken{
					UserID:    cached.UserID,
					Device:    cached.Device,
					Token:     token,
					UpdatedAt: cached.UpdatedAt,
				}, nil
			}
			_ = u.Rdb.Del(ctx, key).Err()
			_ = u.DB.WithContext(ctx).Where("token = ?", token).Delete(&model.RefreshToken{}).Error
			return nil, errors.New("refresh_token不存在或者过期")
		}
		slog.WarnContext(ctx, "解析 refresh_token缓存失败，降级回源，MySQL", "err", unmarshalErr)
	} else if !errors.Is(err, redis.Nil) {
		slog.WarnContext(ctx, "读取 refresh_token缓存失败，降级回源，MySQL", "err", err)
	}
	//缓存未命中，走 MySQL

	var record model.RefreshToken
	if err := u.DB.WithContext(ctx).Where("token = ? ", token).First(&record).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("refresh_token不存在或者过期")
		}
		return nil, errors.New("获取 refresh_token失败：" + err.Error())
	}
	remaining := time.Until(record.UpdatedAt.Add(ttl))
	if remaining <= 0 {
		_ = u.DB.WithContext(ctx).Where("id = ?", record.ID).Delete(&model.RefreshToken{}).Error
		return nil, errors.New("refresh_token不存在或者过期")
	}

	if data, marshalErr := json.Marshal(cachedRefreshToken{
		UserID:    record.UserID,
		Device:    record.Device,
		UpdatedAt: record.UpdatedAt,
	}); marshalErr == nil {
		if setErr := u.Rdb.Set(ctx, key, data, remaining).Err(); setErr != nil {
			slog.WarnContext(ctx, "回填 refresh_token 缓存失败", "user_id", record.UserID, "device", record.Device, "err", setErr)
		}
	}
	return &record, nil
}

func (u *UserRepository) GetUserList(ctx context.Context, keyword string, department string, role string, departmentID uint64, roleID uint64, grade uint, isGraduated *bool, page int, pageSize int, isAll *bool) ([]model.UserInfo, int64, error) {
	var userList []model.UserInfo
	var users []model.User
	var total int64

	query := u.DB.WithContext(ctx).Model(&model.User{}).
		Joins("LEFT JOIN departments ON departments.id = users.department_id").
		Joins("LEFT JOIN roles ON roles.id = users.role_id")
	if departmentID != 0 {
		query = query.Where("users.department_id = ?", departmentID)
	} else if department != "" {
		query = query.Where("departments.name LIKE ?", "%"+department+"%")
	}
	if roleID != 0 {
		query = query.Where("users.role_id = ?", roleID)
	} else if role != "" {
		query = query.Where("roles.name LIKE ?", "%"+role+"%")
	}
	if grade != 0 {
		query = query.Where("users.grade = ?", grade)
	}
	if isGraduated != nil {
		query = query.Where("users.is_graduated = ?", *isGraduated)
	}
	if keyword != "" {
		kw := "%" + keyword + "%"
		query = query.Where("(users.username LIKE ? OR users.name LIKE ? OR users.student_id LIKE ?)", kw, kw, kw)
	}

	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, errors.New("查询用户数量失败: " + err.Error())
	}

	dataQuery := query.Session(&gorm.Session{}).
		Select("users.*").
		Preload("Department").
		Preload("Role")

	if isAll == nil || !*isAll {
		offset := (page - 1) * pageSize
		dataQuery = dataQuery.Limit(pageSize).Offset(offset)
	}

	if err := dataQuery.Find(&users).Error; err != nil {
		return nil, 0, errors.New("查询数据失败")
	}

	interviewerMap := make(map[uint64]bool)
	if len(users) > 0 {
		userIDs := make([]uint64, 0, len(users))
		for _, uItem := range users {
			userIDs = append(userIDs, uItem.ID)
		}
		var interviewerUserIDs []uint64
		_ = u.DB.WithContext(ctx).Model(&model.Interviewer{}).Where("user_id IN ?", userIDs).Pluck("user_id", &interviewerUserIDs).Error
		for _, uid := range interviewerUserIDs {
			interviewerMap[uid] = true
		}
	}

	userList = make([]model.UserInfo, 0, len(users))
	now := time.Now()
	for _, user := range users {
		userInfo := model.UserInfo{
			UserID:      user.ID,
			StudentID:   user.StudentID,
			Username:    user.Username,
			Name:        user.Name,
			Avatar:      model.Avatar{URI: user.Avatar},
			Email:       user.Email,
			Grade:       user.Grade,
			IsGraduated: user.IsGraduated,
		}
		if user.Role != nil {
			userInfo.Role = user.Role.Name
			userInfo.RoleLevel = user.Role.Level
		}
		if user.Department != nil {
			userInfo.Department = user.Department.Name
		}
		if !user.IsGraduated {
			userInfo.IsInterviewer = interviewerMap[user.ID] || (user.Role != nil && user.Role.Level >= 80)
		}
		if user.ScheduledDeleteAt != nil && now.Before(*user.ScheduledDeleteAt) {
			userInfo.ScheduledDeleteAt = user.ScheduledDeleteAt.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04:05")
			userInfo.IsDeleting = true
		}
		userList = append(userList, userInfo)
	}
	return userList, total, nil
}

func (u *UserRepository) SaveVerificationCode(ctx context.Context, id uint64, code string, types string, expire time.Duration) error {
	codeKey := fmt.Sprintf("%d-%sVerificationCode", id, types)
	failKey := fmt.Sprintf("%d-%sVerificationCode-Fails", id, types)
	pipe := u.Rdb.Pipeline()
	pipe.Set(ctx, codeKey, code, expire)
	pipe.Del(ctx, failKey)
	if _, err := pipe.Exec(ctx); err != nil {
		return errors.New("存入 Redis 失败，" + err.Error())
	}
	return nil
}
func (u *UserRepository) DeleteVerificationCode(ctx context.Context, id uint64, types string) error {
	codeKey := fmt.Sprintf("%d-%sVerificationCode", id, types)
	failKey := fmt.Sprintf("%d-%sVerificationCode-Fails", id, types)
	pipe := u.Rdb.Pipeline()
	pipe.Del(ctx, codeKey, failKey)
	if _, err := pipe.Exec(ctx); err != nil {
		return errors.New("删除验证码失败，" + err.Error())
	}
	return nil
}

func (u *UserRepository) SetCooldownNX(ctx context.Context, id uint64, token string, cooldown time.Duration) (bool, error) {
	key := fmt.Sprintf("%d-CoolDown", id)
	success, err := u.Rdb.SetNX(ctx, key, token, cooldown).Result()
	if err != nil {
		return false, errors.New("设置冷却时间失败: " + err.Error())
	}
	return success, nil
}

func (u *UserRepository) DeleteCooldown(ctx context.Context, token string, id uint64) error {
	key := fmt.Sprintf("%d-CoolDown", id)
	return releaseCooldownScript.Run(ctx, u.Rdb, []string{key}, token).Err()
}

// 安全校验验证码
func (u *UserRepository) VerifyAndConsumeVerificationCode(ctx context.Context, id uint64, types string, inputCode string, maxFails int64) error {
	codeKey := fmt.Sprintf("%d-%sVerificationCode", id, types)
	failKey := fmt.Sprintf("%d-%sVerificationCode-Fails", id, types)
	res, err := verifyAndConsumeCodeScript.Run(ctx, u.Rdb, []string{codeKey, failKey}, inputCode, maxFails).Int64()
	if err != nil {
		return errors.New("校验验证码失败: " + err.Error())
	}
	switch res {
	case 1:
		return nil
	case 0:
		return errors.New("验证码错误或已失效")
	case -2:
		return errors.New("验证码错误次数过多，已作废，请重新获取")
	default:
		return errors.New("验证码错误")
	}
}

func (u *UserRepository) BatchUserInfoList(ctx context.Context, items []model.UpdateUserItems) error {
	if len(items) == 0 {
		return nil
	}
	return u.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, item := range items {
			updateData := make(map[string]any)
			if item.DepartmentID != nil {
				updateData["department_id"] = *item.DepartmentID
			}
			if item.RoleID != nil {
				updateData["role_id"] = *item.RoleID
			}
			if item.Grade != nil {
				updateData["grade"] = *item.Grade
			}
			if item.IsGraduated != nil {
				updateData["is_graduated"] = *item.IsGraduated
			}
			if len(updateData) > 0 {
				err := tx.Model(&model.User{}).
					Where("id = ? ", item.UserID).
					Updates(updateData).Error
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (u *UserRepository) GetUsersInfo(ctx context.Context, ids []uint64) (map[uint64]model.BatchUserInfo, error) {
	var userList []model.User
	err := u.DB.WithContext(ctx).Model(&model.User{}).
		Preload("Department").
		Preload("Role").
		Where("id in (?)", ids).
		Find(&userList).Error
	if err != nil {
		return nil, errors.New("批量获取数据失败")
	}
	var res = make(map[uint64]model.BatchUserInfo, len(ids))
	for _, user := range userList {
		temp := model.BatchUserInfo{
			StudentID: user.StudentID,
			Username:  user.Username,
			Name:      user.Name,
		}
		res[user.ID] = temp
	}
	return res, nil
}

func (u *UserRepository) GetUserMapByUserIDs(ctx context.Context, ids []uint64) (map[uint64]model.UserInfo, error) {
	var userList []model.User
	err := u.DB.WithContext(ctx).Model(&model.User{}).
		Preload("Department").
		Preload("Role").
		Where("id in (?)", ids).
		Find(&userList).Error
	if err != nil {
		return nil, err
	}

	res := make(map[uint64]model.UserInfo, len(userList))
	for _, user := range userList {
		departmentName := ""
		roleName := ""
		if user.Department != nil {
			departmentName = user.Department.Name
		}
		if user.Role != nil {
			roleName = user.Role.Name
		}
		res[user.ID] = model.UserInfo{
			UserID:     user.ID,
			StudentID:  user.StudentID,
			Username:   user.Username,
			Name:       user.Name,
			Department: departmentName,
			Role:       roleName,
		}
	}
	return res, nil
}

func (u *UserRepository) FindUsersByIDs(ctx context.Context, ids []uint64) ([]model.User, error) {
	if len(ids) == 0 {
		return []model.User{}, nil
	}
	var users []model.User
	err := u.DB.WithContext(ctx).Where("id IN (?)", ids).Find(&users).Error
	return users, err
}

func (u *UserRepository) DeleteUserByID(ctx context.Context, id uint64) error {
	var tokens []model.RefreshToken
	_ = u.DB.WithContext(ctx).Where("user_id = ?", id).Find(&tokens).Error

	err := u.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", id).Delete(&model.RefreshToken{}).Error; err != nil {
			return err
		}
		result := tx.Delete(&model.User{}, id)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errors.New("数据不存在")
		}
		return nil
	})
	if err != nil {
		return err
	}
	keys := []string{
		fmt.Sprintf("%d-reset_passwordVerificationCode", id),
		fmt.Sprintf("%d-delete_userVerificationCode", id),
		fmt.Sprintf("%d-cancel_deleteVerificationCode", id),
		fmt.Sprintf("%d-CoolDown", id),
	}
	for _, t := range tokens {
		keys = append(keys, refreshTokenKey(t.Token), fmt.Sprintf("%d-%s", id, t.Device))
	}
	if err = u.Rdb.Del(ctx, keys...).Err(); err != nil {
		slog.WarnContext(ctx, "删号后清理 Redis 缓存失败", "user_id", id, "err", err)
	}
	return nil
}

func (u *UserRepository) SetScheduledDeleteAt(ctx context.Context, id uint64, scheduledDeleteAt *time.Time) error {
	return u.DB.WithContext(ctx).Model(&model.User{}).Where("id = ?", id).Update("scheduled_delete_at", scheduledDeleteAt).Error
}

func (u *UserRepository) GetDueScheduledDeleteUsers(ctx context.Context, now time.Time) ([]model.User, error) {
	var users []model.User
	err := u.DB.WithContext(ctx).
		Where("scheduled_delete_at IS NOT NULL AND scheduled_delete_at <= ?", now).
		Find(&users).Error
	return users, err
}

func (u *UserRepository) GetDueGraduationUsers(ctx context.Context, maxGrade uint) ([]model.User, error) {
	var users []model.User
	err := u.DB.WithContext(ctx).
		Preload("Role").
		Where("is_graduated = ? AND grade > 0 AND grade <= ?", false, maxGrade).
		Find(&users).Error
	return users, err
}

func (u *UserRepository) GraduateUsers(ctx context.Context, nonDevIDs []uint64, devIDs []uint64, memberRoleID uint64, defaultDeptID uint64) error {
	if len(nonDevIDs) == 0 && len(devIDs) == 0 {
		return nil
	}
	return u.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(nonDevIDs) > 0 {
			if err := tx.Model(&model.User{}).
				Where("id IN (?) AND is_graduated = ?", nonDevIDs, false).
				Updates(map[string]any{
					"is_graduated":  true,
					"department_id": defaultDeptID,
					"role_id":       memberRoleID,
				}).Error; err != nil {
				return err
			}
		}
		if len(devIDs) > 0 {
			if err := tx.Model(&model.User{}).
				Where("id IN (?) AND is_graduated = ?", devIDs, false).
				Updates(map[string]any{
					"is_graduated": true,
				}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
