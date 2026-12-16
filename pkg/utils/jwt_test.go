package utils

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestGenerateAndParseToken(t *testing.T) {
	secret := "test-secret-key-12345"
	name := "张三"
	userID := uint64(1001)
	studentID := "20240101"
	expireMinute := 60

	tokenStr, err := GenerateToken(name, userID, studentID, secret, expireMinute)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}
	if tokenStr == "" {
		t.Fatal("token string is empty")
	}

	claims, err := ParseToken(tokenStr, secret)
	if err != nil {
		t.Fatalf("ParseToken failed: %v", err)
	}

	if claims.Name != name {
		t.Errorf("expected name %s, got %s", name, claims.Name)
	}
	if claims.UserID != userID {
		t.Errorf("expected userID %d, got %d", userID, claims.UserID)
	}
	if claims.StudentID != studentID {
		t.Errorf("expected studentID %s, got %s", studentID, claims.StudentID)
	}
	if claims.Issuer != "OAA" {
		t.Errorf("expected issuer OAA, got %s", claims.Issuer)
	}
}

func TestParseToken_Expired(t *testing.T) {
	secret := "test-secret-key-12345"
	// 传负数过期时间生成已过期 Token
	tokenStr, err := GenerateToken("李四", 1002, "20240102", secret, -1)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}

	_, err = ParseToken(tokenStr, secret)
	if err == nil {
		t.Fatal("expected error for expired token, but got nil")
	}
}

func TestParseToken_InvalidSecret(t *testing.T) {
	secret := "test-secret-key-12345"
	wrongSecret := "wrong-secret-key-99999"
	tokenStr, err := GenerateToken("王五", 1003, "20240103", secret, 30)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}

	_, err = ParseToken(tokenStr, wrongSecret)
	if err == nil {
		t.Fatal("expected error for invalid secret, but got nil")
	}
}

func TestParseToken_Malformed(t *testing.T) {
	_, err := ParseToken("not-a-valid-jwt-token", "secret")
	if err == nil {
		t.Fatal("expected error for malformed token, but got nil")
	}
}

func TestParseToken_RejectsNonHS256Algorithm(t *testing.T) {
	secret := "test-secret-key-12345"
	claims := MyClaims{
		Name:      "攻击者",
		UserID:    9999,
		StudentID: "20249999",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			Issuer:    "OAA",
		},
	}

	// 即使使用完全相同的 secret，改用 HS512 签发也必须被算法白名单拦截
	token := jwt.NewWithClaims(jwt.SigningMethodHS512, claims)
	tokenStr, err := token.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("SignedString failed: %v", err)
	}

	if _, err := ParseToken(tokenStr, secret); err == nil {
		t.Fatal("expected ParseToken to reject non-HS256 algorithm, got nil")
	}
}
