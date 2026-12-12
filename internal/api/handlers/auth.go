package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"webhooklens/internal/api/middleware"
	"webhooklens/internal/config"
	"webhooklens/internal/mailer"
	"webhooklens/internal/models"
	"webhooklens/internal/store"
)

const (
	minPasswordLength = 8
	maxPasswordBytes  = 72 // bcrypt hard limit
)

// dummyPasswordHash is used during Login when an email does not exist so response
// timing matches an existing user and prevents account enumeration timing oracles.
var dummyPasswordHash = func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("webhooklens-dummy-timing-guard-password"), bcrypt.DefaultCost)
	return h
}()

type AuthHandler struct {
	store  store.Store
	cfg    *config.Config
	mailer mailer.Mailer
}

func NewAuthHandler(store store.Store, cfg *config.Config, mailer mailer.Mailer) *AuthHandler {
	return &AuthHandler{
		store:  store,
		cfg:    cfg,
		mailer: mailer,
	}
}

type registerRequest struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Email     string `json:"email"`
	Password  string `json:"password"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type resendVerificationRequest struct {
	Email string `json:"email"`
}

type authResponse struct {
	Token string       `json:"token"`
	User  *models.User `json:"user"`
}

type registerResponse struct {
	Message string       `json:"message"`
	User    *models.User `json:"user"`
}

func validateEmail(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
		return "", errors.New("valid email is required")
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil || parsed.Address == "" || parsed.Address != trimmed {
		return "", errors.New("valid email is required")
	}
	return strings.ToLower(parsed.Address), nil
}

func generateHexToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	req.FirstName = strings.TrimSpace(req.FirstName)
	req.LastName = strings.TrimSpace(req.LastName)

	if req.FirstName == "" || strings.ContainsAny(req.FirstName, "\r\n") {
		respondError(w, http.StatusBadRequest, "valid first name is required")
		return
	}
	if req.LastName == "" || strings.ContainsAny(req.LastName, "\r\n") {
		respondError(w, http.StatusBadRequest, "valid last name is required")
		return
	}

	cleanEmail, err := validateEmail(req.Email)
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	if len(req.Password) < minPasswordLength {
		respondError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	if len([]byte(req.Password)) > maxPasswordBytes {
		respondError(w, http.StatusBadRequest, "password must be at most 72 bytes")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to process password")
		return
	}

	user := &models.User{
		ID:           uuid.New(),
		FirstName:    req.FirstName,
		LastName:     req.LastName,
		Email:        cleanEmail,
		PasswordHash: string(hash),
		IsVerified:   false,
		CreatedAt:    time.Now().UTC(),
	}

	if err := h.store.Users().Create(r.Context(), user); err != nil {
		if errors.Is(err, store.ErrDuplicateEmail) {
			respondError(w, http.StatusConflict, "email already registered")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to create user")
		return
	}

	verificationToken, err := generateHexToken(32)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate verification token")
		return
	}

	ev := &models.EmailVerification{
		ID:        uuid.New(),
		UserID:    user.ID,
		Token:     verificationToken,
		ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
		CreatedAt: time.Now().UTC(),
	}

	if err := h.store.Users().CreateEmailVerification(r.Context(), ev); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate email verification")
		return
	}

	go func(email, firstName, tok string) {
		if err := h.mailer.SendVerificationEmail(email, firstName, tok); err != nil {
			slog.Error("verification_email_send_failed", "email", email, "error", err)
		}
	}(user.Email, user.FirstName, verificationToken)

	respondJSON(w, http.StatusCreated, registerResponse{
		Message: "User registered successfully. A verification link has been sent to your email.",
		User:    user,
	})
}

func (h *AuthHandler) VerifyEmail(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token == "" {
		respondError(w, http.StatusBadRequest, "verification token is required")
		return
	}

	ev, err := h.store.Users().GetEmailVerificationByToken(r.Context(), token)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusBadRequest, "invalid or expired verification token")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to verify email")
		return
	}

	if time.Now().UTC().After(ev.ExpiresAt) {
		_ = h.store.Users().DeleteEmailVerification(r.Context(), token)
		respondError(w, http.StatusBadRequest, "verification token has expired")
		return
	}

	if err := h.store.Users().SetVerified(r.Context(), ev.UserID); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to activate account")
		return
	}

	_ = h.store.Users().DeleteEmailVerification(r.Context(), token)

	user, err := h.store.Users().GetByID(r.Context(), ev.UserID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to load verified user profile")
		return
	}

	jwtToken, err := middleware.GenerateToken(user.ID, user.Email, h.cfg.JWTSecret, h.cfg.JWTExpiration)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "email verified, but token generation failed")
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"message": "Email verified successfully.",
		"token":   jwtToken,
		"user":    user,
	})
}

func (h *AuthHandler) ResendVerification(w http.ResponseWriter, r *http.Request) {
	const genericMsg = "If an unverified account with this email exists, a new verification link has been sent."

	var req resendVerificationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	cleanEmail, err := validateEmail(req.Email)
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	user, err := h.store.Users().GetByEmail(r.Context(), cleanEmail)
	if err != nil || user.IsVerified {
		// Return identical response for unknown and already-verified emails to prevent enumeration
		respondJSON(w, http.StatusOK, map[string]string{"message": genericMsg})
		return
	}

	_ = h.store.Users().DeleteEmailVerificationsByUserID(r.Context(), user.ID)

	verificationToken, err := generateHexToken(32)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate verification token")
		return
	}

	ev := &models.EmailVerification{
		ID:        uuid.New(),
		UserID:    user.ID,
		Token:     verificationToken,
		ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
		CreatedAt: time.Now().UTC(),
	}

	if err := h.store.Users().CreateEmailVerification(r.Context(), ev); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate email verification")
		return
	}

	go func(email, firstName, tok string) {
		if err := h.mailer.SendVerificationEmail(email, firstName, tok); err != nil {
			slog.Error("verification_email_send_failed", "email", email, "error", err)
		}
	}(user.Email, user.FirstName, verificationToken)

	respondJSON(w, http.StatusOK, map[string]string{"message": genericMsg})
}

func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	cleanEmail, err := validateEmail(req.Email)
	if err != nil || req.Password == "" {
		respondError(w, http.StatusBadRequest, "email and password are required")
		return
	}
	if len([]byte(req.Password)) > maxPasswordBytes {
		respondError(w, http.StatusUnauthorized, "invalid email or password")
		return
	}

	user, err := h.store.Users().GetByEmail(r.Context(), cleanEmail)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// Run dummy bcrypt comparison to eliminate user-existence timing oracle
			_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(req.Password))
			respondError(w, http.StatusUnauthorized, "invalid email or password")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to authenticate")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		respondError(w, http.StatusUnauthorized, "invalid email or password")
		return
	}

	if !user.IsVerified {
		respondError(w, http.StatusForbidden, "email is not verified, please check your inbox or request a new verification link")
		return
	}

	token, err := middleware.GenerateToken(user.ID, user.Email, h.cfg.JWTSecret, h.cfg.JWTExpiration)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate authentication token")
		return
	}

	respondJSON(w, http.StatusOK, authResponse{
		Token: token,
		User:  user,
	})
}

func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok || userID == uuid.Nil {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	user, err := h.store.Users().GetByID(r.Context(), userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "user not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve user profile")
		return
	}

	respondJSON(w, http.StatusOK, user)
}
