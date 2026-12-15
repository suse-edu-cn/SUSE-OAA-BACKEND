package repository

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"suseoaa/internal/model"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func setupTestUserRepo(t *testing.T) (*UserRepository, *miniredis.Miniredis) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{
		Addr:        mr.Addr(),
		MaxRetries:  -1,
		DialTimeout: 200 * time.Millisecond,
	})
	t.Cleanup(func() {
		_ = rdb.Close()
	})

	repo := NewUserRepository(nil, rdb)
	return repo, mr
}

// 1. 测试验证码正确校验并消费（防重放）
func TestVerifyAndConsume_Success(t *testing.T) {
	repo, mr := setupTestUserRepo(t)
	ctx := context.Background()
	const userID = uint64(1001)
	const scene = "reset_password"
	const validCode = "654321"

	// 存入有效验证码
	err := repo.SaveVerificationCode(ctx, userID, validCode, scene, 5*time.Minute)
	if err != nil {
		t.Fatalf("failed to save code: %v", err)
	}

	// 首次校验正确验证码：必须成功
	err = repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, validCode, 5)
	if err != nil {
		t.Fatalf("expected verify success, got: %v", err)
	}

	// 再次校验相同验证码：必须失败（已消费，防重放）
	err = repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, validCode, 5)
	if err == nil || err.Error() != "验证码错误或已失效" {
		t.Fatalf("expected '验证码错误或已失效' on second consume, got: %v", err)
	}

	// 验证 Redis 中对应 Key 确实不存在
	codeKey := "1001-reset_passwordVerificationCode"
	if mr.Exists(codeKey) {
		t.Fatalf("expected code key to be deleted from redis")
	}
}

// 2. 测试输错 1~4 次累计计数，验证码保留
func TestVerifyAndConsume_WrongCodeCount(t *testing.T) {
	repo, mr := setupTestUserRepo(t)
	ctx := context.Background()
	const userID = uint64(1002)
	const scene = "delete_user"
	const validCode = "123456"

	_ = repo.SaveVerificationCode(ctx, userID, validCode, scene, 5*time.Minute)

	// 连续输错 3 次
	for i := 1; i <= 3; i++ {
		err := repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, "000000", 5)
		if err == nil || err.Error() != "验证码错误" {
			t.Fatalf("attempt %d: expected '验证码错误', got: %v", i, err)
		}
	}

	// 校验失败计数器为 3
	failKey := "1002-delete_userVerificationCode-Fails"
	fails, _ := mr.Get(failKey)
	if fails != "3" {
		t.Fatalf("expected fails count 3, got: %s", fails)
	}

	// 第 4 次输入正确验证码：依然允许通过！
	err := repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, validCode, 5)
	if err != nil {
		t.Fatalf("expected success with correct code after 3 fails, got: %v", err)
	}
}

// 3. 测试输错 5 次触发熔断作废
func TestVerifyAndConsume_MaxFailsFuse(t *testing.T) {
	repo, mr := setupTestUserRepo(t)
	ctx := context.Background()
	const userID = uint64(1003)
	const scene = "reset_password"
	const validCode = "888888"

	_ = repo.SaveVerificationCode(ctx, userID, validCode, scene, 5*time.Minute)

	// 前 4 次输错
	for i := 1; i <= 4; i++ {
		err := repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, "wrong", 5)
		if err == nil || err.Error() != "验证码错误" {
			t.Fatalf("attempt %d: expected '验证码错误', got: %v", i, err)
		}
	}

	// 第 5 次输错：触发熔断作废
	err := repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, "wrong", 5)
	if err == nil || err.Error() != "验证码错误次数过多，已作废，请重新获取" {
		t.Fatalf("attempt 5: expected fuse error, got: %v", err)
	}

	// 验证 Redis 中的验证码已被彻底物理删除
	codeKey := "1003-reset_passwordVerificationCode"
	if mr.Exists(codeKey) {
		t.Fatalf("expected verification code to be deleted after 5 failed attempts")
	}

	// 哪怕此时再输入原真实密码，也无法通过
	err = repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, validCode, 5)
	if err == nil || err.Error() != "验证码错误或已失效" {
		t.Fatalf("expected '验证码错误或已失效' after fuse, got: %v", err)
	}
}

// 4. 测试基于 Redis Lua 脚本的 CAS 冷却锁安全释放
func TestCooldown_LuaCASRelease(t *testing.T) {
	repo, mr := setupTestUserRepo(t)
	ctx := context.Background()
	const userID = uint64(1004)
	const tokenA = "uuid-token-a-1111"
	const tokenB = "uuid-token-b-2222"

	// 1. 请求 A 成功获取冷却锁
	acquired, err := repo.SetCooldownNX(ctx, userID, tokenA, time.Minute)
	if err != nil || !acquired {
		t.Fatalf("expected acquire cooldown success, got: %v, %v", acquired, err)
	}

	// 2. 冷却期内再次申请，必须被拒绝（防并发穿透）
	acquired, err = repo.SetCooldownNX(ctx, userID, tokenB, time.Minute)
	if err != nil || acquired {
		t.Fatalf("expected acquire cooldown rejected during cooldown, got: %v", acquired)
	}

	// 3. 模拟请求 B（拿着错误的 tokenB）尝试删除请求 A 的锁：必须被 Lua CAS 拦截，拒绝删除！
	err = repo.DeleteCooldown(ctx, tokenB, userID)
	if err != nil {
		t.Fatalf("unexpected lua error: %v", err)
	}
	cooldownKey := "1004-CoolDown"
	if !mr.Exists(cooldownKey) {
		t.Fatalf("lock was incorrectly deleted by wrong token!")
	}

	// 4. 只有请求 A（拿着正确的 tokenA）才能真正释放冷却锁！
	err = repo.DeleteCooldown(ctx, tokenA, userID)
	if err != nil {
		t.Fatalf("unexpected lua error: %v", err)
	}
	if mr.Exists(cooldownKey) {
		t.Fatalf("lock should have been deleted by correct token")
	}

	// 5. 释放后，可以再次正常加锁
	acquired, err = repo.SetCooldownNX(ctx, userID, tokenB, time.Minute)
	if err != nil || !acquired {
		t.Fatalf("expected acquire success after release, got: %v, %v", acquired, err)
	}
}

func setupTestUserRepoWithDB(t *testing.T, refreshDays ...uint) (*UserRepository, *gorm.DB, *miniredis.Miniredis) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite in-memory db: %v", err)
	}
	if err := db.AutoMigrate(&model.User{}, &model.RefreshToken{}); err != nil {
		t.Fatalf("failed to migrate tables: %v", err)
	}

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{
		Addr:        mr.Addr(),
		MaxRetries:  -1,
		DialTimeout: 200 * time.Millisecond,
	})
	t.Cleanup(func() {
		_ = rdb.Close()
	})

	repo := NewUserRepository(db, rdb, refreshDays...)
	return repo, db, mr
}

// 5. 测试 Redis 命中时零 MySQL 查询直接返回
func TestRefreshToken_RedisHitWithoutDB(t *testing.T) {
	repo, db, _ := setupTestUserRepoWithDB(t, 15)
	ctx := context.Background()

	if err := repo.SaveRefreshToken(ctx, 2001, "web", "tok-redis-hit"); err != nil {
		t.Fatalf("SaveRefreshToken failed: %v", err)
	}

	// 故意删除 DB 记录：如果 GetRefreshTokenByToken 先查 Redis，应该依然命中返回
	if err := db.Where("token = ?", "tok-redis-hit").Delete(&model.RefreshToken{}).Error; err != nil {
		t.Fatalf("failed to delete db row: %v", err)
	}

	rec, err := repo.GetRefreshTokenByToken(ctx, "tok-redis-hit")
	if err != nil {
		t.Fatalf("expected Redis hit, got err: %v", err)
	}
	if rec.UserID != 2001 || rec.Device != "web" || rec.Token != "tok-redis-hit" {
		t.Fatalf("unexpected record: %+v", rec)
	}
}

// 6. 测试同设备重登（顶号）时旧 token 缓存立即失效，且 DB 仅保留一条记录
func TestRefreshToken_SameDeviceKickOldToken(t *testing.T) {
	repo, db, mr := setupTestUserRepoWithDB(t, 15)
	ctx := context.Background()

	if err := repo.SaveRefreshToken(ctx, 2002, "android", "tok-old"); err != nil {
		t.Fatalf("save old token failed: %v", err)
	}
	if err := repo.SaveRefreshToken(ctx, 2002, "android", "tok-new"); err != nil {
		t.Fatalf("save new token failed: %v", err)
	}

	// 旧 token 缓存必须被删除且校验失败
	if mr.Exists(refreshTokenKey("tok-old")) {
		t.Fatalf("expected old token key to be deleted from redis")
	}
	if _, err := repo.GetRefreshTokenByToken(ctx, "tok-old"); err == nil {
		t.Fatalf("expected old token to be rejected")
	}

	// 新 token 必须有效
	rec, err := repo.GetRefreshTokenByToken(ctx, "tok-new")
	if err != nil || rec.UserID != 2002 {
		t.Fatalf("expected new token valid, got rec=%+v err=%v", rec, err)
	}

	// 同设备在 DB 中只能有一条记录（验证 OnConflict upsert）
	var count int64
	db.Model(&model.RefreshToken{}).Where("user_id = ? AND device = ?", 2002, "android").Count(&count)
	if count != 1 {
		t.Fatalf("expected 1 db row for same user+device, got %d", count)
	}
}

// 7. 测试 Redis 重启丢缓存后回源 MySQL，且按剩余有效期回填（不再续满 15 天）
func TestRefreshToken_CacheMissFallbackAndRemainingTTL(t *testing.T) {
	repo, db, mr := setupTestUserRepoWithDB(t, 15)
	ctx := context.Background()

	if err := repo.SaveRefreshToken(ctx, 2003, "web", "tok-miss"); err != nil {
		t.Fatalf("SaveRefreshToken failed: %v", err)
	}

	// 模拟 5 天前签发 + Redis 重启清空
	fiveDaysAgo := time.Now().Add(-5 * 24 * time.Hour)
	if err := db.Model(&model.RefreshToken{}).Where("token = ?", "tok-miss").UpdateColumn("updated_at", fiveDaysAgo).Error; err != nil {
		t.Fatalf("update updated_at failed: %v", err)
	}
	mr.FlushAll()

	rec, err := repo.GetRefreshTokenByToken(ctx, "tok-miss")
	if err != nil {
		t.Fatalf("expected MySQL fallback success, got err: %v", err)
	}
	if rec.UserID != 2003 || rec.Device != "web" {
		t.Fatalf("unexpected record: %+v", rec)
	}

	// 回填后的 TTL 应接近剩余 10 天（9~11 天），而非重新续满 15 天
	ttl := mr.TTL(refreshTokenKey("tok-miss"))
	if ttl < 9*24*time.Hour || ttl > 11*24*time.Hour {
		t.Fatalf("expected refilled TTL around 10 days, got %v", ttl)
	}
}

// 8. 测试过期 token 不会从 MySQL 复活，且会清理库中陈旧记录
func TestRefreshToken_ExpiredDoesNotRevive(t *testing.T) {
	repo, db, mr := setupTestUserRepoWithDB(t, 15)
	ctx := context.Background()

	if err := repo.SaveRefreshToken(ctx, 2004, "web", "tok-expired"); err != nil {
		t.Fatalf("SaveRefreshToken failed: %v", err)
	}

	// 模拟 16 天前签发 + Redis 已到期消失
	sixteenDaysAgo := time.Now().Add(-16 * 24 * time.Hour)
	if err := db.Model(&model.RefreshToken{}).Where("token = ?", "tok-expired").UpdateColumn("updated_at", sixteenDaysAgo).Error; err != nil {
		t.Fatalf("update updated_at failed: %v", err)
	}
	mr.FlushAll()

	_, err := repo.GetRefreshTokenByToken(ctx, "tok-expired")
	if err == nil || err.Error() != "refresh_token不存在或者过期" {
		t.Fatalf("expected expired error, got: %v", err)
	}
	if mr.Exists(refreshTokenKey("tok-expired")) {
		t.Fatalf("expired token must not be written back to redis")
	}

	var count int64
	db.Model(&model.RefreshToken{}).Where("token = ?", "tok-expired").Count(&count)
	if count != 0 {
		t.Fatalf("expected expired db record to be deleted, got count=%d", count)
	}
}

// 9. 测试 Redis 宕机时读/写/删均自动降级到 MySQL，不阻断主流程
func TestRefreshToken_RedisDownFallbackToMySQL(t *testing.T) {
	repo, _, mr := setupTestUserRepoWithDB(t, 15)
	ctx := context.Background()

	if err := repo.SaveRefreshToken(ctx, 2005, "web", "tok-down-1"); err != nil {
		t.Fatalf("SaveRefreshToken failed: %v", err)
	}

	// 模拟 Redis 宕机
	mr.Close()

	// 读：降级 MySQL 依然通过
	rec, err := repo.GetRefreshTokenByToken(ctx, "tok-down-1")
	if err != nil || rec.UserID != 2005 {
		t.Fatalf("expected MySQL fallback when Redis down, got rec=%+v err=%v", rec, err)
	}

	// 写：先写 MySQL，Redis 失败降级不报错
	if err := repo.SaveRefreshToken(ctx, 2005, "web", "tok-down-2"); err != nil {
		t.Fatalf("expected SaveRefreshToken degrade gracefully when Redis down, got: %v", err)
	}

	// 删：先删 MySQL，Redis 失败降级不报错，且后续校验立即失效
	if err := repo.DeleteRefreshToken(ctx, 2005, "web"); err != nil {
		t.Fatalf("expected DeleteRefreshToken degrade gracefully when Redis down, got: %v", err)
	}
	if _, err := repo.GetRefreshTokenByToken(ctx, "tok-down-2"); err == nil {
		t.Fatalf("expected token rejected after logout even with Redis down")
	}
}

// 10. 测试多端登出与删号后彻底清理 Redis + MySQL
func TestRefreshToken_LogoutAndDeleteUserCleanup(t *testing.T) {
	repo, db, mr := setupTestUserRepoWithDB(t, 15)
	ctx := context.Background()

	user := model.User{
		StudentID: "20240001",
		Username:  "testuser",
		Name:      "测试用户",
		Email:     "test@example.com",
		Password:  "hashed",
		Grade:     2024,
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user failed: %v", err)
	}

	if err := repo.SaveRefreshToken(ctx, user.ID, "web", "tok-web"); err != nil {
		t.Fatalf("save web token failed: %v", err)
	}
	if err := repo.SaveRefreshToken(ctx, user.ID, "android", "tok-android"); err != nil {
		t.Fatalf("save android token failed: %v", err)
	}

	// 单端登出 web：只失效 web，不影响 android
	if err := repo.DeleteRefreshToken(ctx, user.ID, "web"); err != nil {
		t.Fatalf("DeleteRefreshToken failed: %v", err)
	}
	if _, err := repo.GetRefreshTokenByToken(ctx, "tok-web"); err == nil {
		t.Fatalf("expected web token invalidated after logout")
	}
	if _, err := repo.GetRefreshTokenByToken(ctx, "tok-android"); err != nil {
		t.Fatalf("expected android token still valid, got: %v", err)
	}

	// 删号：彻底清理所有剩余设备 token（DB + Redis）
	if err := repo.DeleteUserByID(ctx, user.ID); err != nil {
		t.Fatalf("DeleteUserByID failed: %v", err)
	}
	if mr.Exists(refreshTokenKey("tok-android")) {
		t.Fatalf("expected android token removed from redis after DeleteUserByID")
	}
	if _, err := repo.GetRefreshTokenByToken(ctx, "tok-android"); err == nil {
		t.Fatalf("expected android token invalid after DeleteUserByID")
	}
}

// 11. 测试高并发重放正确验证码：20 个协程同时提交正确码，严格只能成功 1 次
func TestVerifyAndConsume_ConcurrentReplayOnlyOnce(t *testing.T) {
	repo, _ := setupTestUserRepo(t)
	ctx := context.Background()
	const userID = uint64(3001)
	const scene = "reset_password"
	const validCode = "998877"

	if err := repo.SaveVerificationCode(ctx, userID, validCode, scene, 5*time.Minute); err != nil {
		t.Fatalf("SaveVerificationCode failed: %v", err)
	}

	const workers = 20
	start := make(chan struct{})
	var wg sync.WaitGroup
	var successCount atomic.Int64
	var expiredCount atomic.Int64

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, validCode, 5)
			if err == nil {
				successCount.Add(1)
			} else if err.Error() == "验证码错误或已失效" {
				expiredCount.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if successCount.Load() != 1 || expiredCount.Load() != workers-1 {
		t.Fatalf("expected 1 success and %d expired, got success=%d expired=%d",
			workers-1, successCount.Load(), expiredCount.Load())
	}
}

// 12. 测试高并发爆破熔断：50 个协程同时猜错码，严格在第 5 次熔断，其余 45 次直接判定已失效
func TestVerifyAndConsume_ConcurrentBruteForceFuse(t *testing.T) {
	repo, mr := setupTestUserRepo(t)
	ctx := context.Background()
	const userID = uint64(3002)
	const scene = "reset_password"
	const validCode = "112233"

	if err := repo.SaveVerificationCode(ctx, userID, validCode, scene, 5*time.Minute); err != nil {
		t.Fatalf("SaveVerificationCode failed: %v", err)
	}

	const workers = 50
	start := make(chan struct{})
	var wg sync.WaitGroup
	var wrongCount atomic.Int64
	var fuseCount atomic.Int64
	var expiredCount atomic.Int64

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, "000000", 5)
			if err == nil {
				t.Errorf("wrong code must never succeed")
				return
			}
			switch err.Error() {
			case "验证码错误":
				wrongCount.Add(1)
			case "验证码错误次数过多，已作废，请重新获取":
				fuseCount.Add(1)
			case "验证码错误或已失效":
				expiredCount.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if wrongCount.Load() != 4 || fuseCount.Load() != 1 || expiredCount.Load() != workers-5 {
		t.Fatalf("expected wrong=4 fuse=1 expired=%d, got wrong=%d fuse=%d expired=%d",
			workers-5, wrongCount.Load(), fuseCount.Load(), expiredCount.Load())
	}
	if mr.Exists("3002-reset_passwordVerificationCode") || mr.Exists("3002-reset_passwordVerificationCode-Fails") {
		t.Fatalf("expected both codeKey and failKey deleted after fuse")
	}
}

// 13. 测试重发新验证码时自动清零旧失败计数
func TestSaveVerificationCode_ResetsFailCounter(t *testing.T) {
	repo, mr := setupTestUserRepo(t)
	ctx := context.Background()
	const userID = uint64(3003)
	const scene = "delete_user"

	_ = repo.SaveVerificationCode(ctx, userID, "111111", scene, 5*time.Minute)
	for i := 0; i < 4; i++ {
		_ = repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, "000000", 5)
	}

	// 重新发送新验证码：必须清理掉之前的 4 次失败记录
	if err := repo.SaveVerificationCode(ctx, userID, "222222", scene, 5*time.Minute); err != nil {
		t.Fatalf("SaveVerificationCode failed: %v", err)
	}
	if mr.Exists("3003-delete_userVerificationCode-Fails") {
		t.Fatalf("expected fail counter reset when saving a new verification code")
	}

	// 拿新验证码输错 1 次：不应触发 5 次熔断，之后输正确码仍应通过
	err := repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, "000000", 5)
	if err == nil || err.Error() != "验证码错误" {
		t.Fatalf("expected single wrong attempt error, got: %v", err)
	}
	if err := repo.VerifyAndConsumeVerificationCode(ctx, userID, scene, "222222", 5); err != nil {
		t.Fatalf("expected new valid code to succeed, got: %v", err)
	}
}
