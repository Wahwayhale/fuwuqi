package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"golang.org/x/crypto/bcrypt"
)

const (
	jwtIssuer   = "homeserv"
	jwtAudience = "homeserv-api"
)

type Claims struct {
	Username string `json:"username"`
	Role     string `json:"role"`
	jwt.RegisteredClaims
}

func (s *Server) generateToken(username, role string) (string, error) {
	claims := Claims{
		Username: username,
		Role:     role,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(7 * 24 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			Issuer:    jwtIssuer,
			Audience:  jwt.ClaimStrings{jwtAudience},
			Subject:   username,
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secret)
}

func (s *Server) authMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		var tokenStr string
		auth := c.GetHeader("Authorization")
		if len(auth) >= 7 && auth[:7] == "Bearer " {
			tokenStr = auth[7:]
		} else {
			// Support token via query parameter for SSE connections (EventSource cannot set headers)
			tokenStr = c.Query("token")
		}
		if tokenStr == "" {
			fail(c, http.StatusUnauthorized, "unauthorized")
			c.Abort()
			return
		}
		claims := &Claims{}
		token, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (any, error) {
			if t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
				return nil, fmt.Errorf("unexpected signing method: %s", t.Method.Alg())
			}
			return s.secret, nil
		}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithIssuer(jwtIssuer), jwt.WithAudience(jwtAudience))
		if err != nil || !token.Valid {
			fail(c, http.StatusUnauthorized, "invalid token")
			c.Abort()
			return
		}
		c.Set("username", claims.Username)
		c.Set("role", claims.Role)
		c.Next()
	}
}

func (s *Server) adminMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		role, _ := c.Get("role")
		if role != "admin" {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": -1, "message": "admin access required"})
			return
		}
		c.Next()
	}
}

func (s *Server) authStatus(c *gin.Context) {
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		fail(c, http.StatusInternalServerError, "check initialization status failed")
		return
	}
	ok(c, gin.H{"initialized": count > 0})
}

func (s *Server) authSetup(c *gin.Context) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()

	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		fail(c, http.StatusInternalServerError, "check initialization status failed")
		return
	}
	if count > 0 {
		fail(c, http.StatusConflict, "already initialized")
		return
	}

	var req struct {
		Username string `json:"username" binding:"required,min=2,max=64"`
		Password string `json:"password" binding:"required,min=10,max=128"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		fail(c, http.StatusInternalServerError, "hash password failed")
		return
	}

	id := generateID()
	_, err = s.db.Exec(
		"INSERT INTO users (id, username, password_hash, role) VALUES (?, ?, ?, 'admin')",
		id, req.Username, string(hash),
	)
	if err != nil {
		fail(c, http.StatusInternalServerError, "create user failed")
		return
	}

	token, err := s.generateToken(req.Username, "admin")
	if err != nil {
		fail(c, http.StatusInternalServerError, "generate token failed")
		return
	}
	ok(c, gin.H{"token": token, "username": req.Username})
}

func (s *Server) authLogin(c *gin.Context) {
	var req struct {
		Username string `json:"username" binding:"required"`
		Password string `json:"password" binding:"required,max=128"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	var id2, username, passwordHash, role string
	err := s.db.QueryRow(
		"SELECT id, username, password_hash, role FROM users WHERE username = ?",
		req.Username,
	).Scan(&id2, &username, &passwordHash, &role)
	if err != nil {
		fail(c, http.StatusUnauthorized, "invalid credentials")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.Password)); err != nil {
		fail(c, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if role != "admin" {
		fail(c, http.StatusForbidden, "administrator account required")
		return
	}

	token, err := s.generateToken(req.Username, role)
	if err != nil {
		fail(c, http.StatusInternalServerError, "generate token failed")
		return
	}
	ok(c, gin.H{"token": token, "username": req.Username})
}
