package web

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	internfs "github.com/1368129224/tgshelf/internal/fs"
)

const (
	authFileVersion   = 1
	pbkdf2Iterations  = 210000
	pbkdf2KeyLen      = 32
	saltLen           = 16
	sessionSecretLen  = 32
	minPasswordLen    = 6
	maxPasswordLen    = 128
	authReloadTTL     = time.Second
	sessionCookieName = "tgshelf_session"
	sessionTTL        = 7 * 24 * time.Hour
)

type storedAuth struct {
	Version       int       `json:"version"`
	Username      string    `json:"username"`
	Salt          string    `json:"salt"`
	Hash          string    `json:"hash"`
	Iterations    int       `json:"iterations"`
	SessionSecret string    `json:"session_secret,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type authStatus struct {
	Enabled   bool       `json:"enabled"`
	Username  string     `json:"username"`
	Source    string     `json:"source"` // "file", "env", or "none"
	Writable  bool       `json:"writable"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type authManager struct {
	mu             sync.RWMutex
	path           string
	fallbackUser   string
	fallbackPass   string
	fallbackSecret []byte
	stored         *storedAuth
	storedSecret   []byte
	fileMtime      time.Time
	lastCheck      time.Time
}

func newAuthManager(path, fallbackUser, fallbackPass string) *authManager {
	if fallbackUser == "" {
		fallbackUser = DefaultUser
	}
	fbSecret := make([]byte, sessionSecretLen)
	_, _ = rand.Read(fbSecret)

	a := &authManager{
		path:           strings.TrimSpace(path),
		fallbackUser:   fallbackUser,
		fallbackPass:   fallbackPass,
		fallbackSecret: fbSecret,
	}
	a.reloadLocked(true)
	return a
}

func (a *authManager) maybeReload() {
	if a.path == "" {
		return
	}
	a.mu.RLock()
	fresh := time.Since(a.lastCheck) < authReloadTTL
	a.mu.RUnlock()
	if fresh {
		return
	}
	a.mu.Lock()
	a.reloadLocked(false)
	a.mu.Unlock()
}

func (a *authManager) reloadLocked(force bool) {
	if a.path == "" {
		return
	}
	a.lastCheck = time.Now()
	fi, err := os.Stat(a.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			a.stored = nil
			a.storedSecret = nil
			a.fileMtime = time.Time{}
		}
		return
	}
	if !force && a.stored != nil && fi.ModTime().Equal(a.fileMtime) {
		return
	}
	raw, err := os.ReadFile(a.path) // #nosec G304 -- path is the server's configured web_auth.json file
	if err != nil {
		return
	}
	var sa storedAuth
	if err := json.Unmarshal(raw, &sa); err != nil {
		return
	}
	if sa.Username == "" || sa.Salt == "" || sa.Hash == "" || sa.Iterations <= 0 {
		return
	}
	var sec []byte
	if sa.SessionSecret != "" {
		if decoded, derr := hex.DecodeString(sa.SessionSecret); derr == nil && len(decoded) >= 16 {
			sec = decoded
		}
	}
	if len(sec) == 0 {
		// Derive a deterministic signing key from the stored hash if an older file lacked session_secret.
		sum := sha256.Sum256([]byte(sa.Username + ":" + sa.Salt + ":" + sa.Hash))
		sec = sum[:]
	}
	a.stored = &sa
	a.storedSecret = sec
	a.fileMtime = fi.ModTime()
}

func (a *authManager) enabled() bool {
	a.maybeReload()
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.stored != nil || a.fallbackPass != ""
}

func (a *authManager) activeUserAndSecret() (string, []byte) {
	a.maybeReload()
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.stored != nil {
		return a.stored.Username, a.storedSecret
	}
	return a.fallbackUser, a.fallbackSecret
}

func (a *authManager) verify(user, pass string) bool {
	a.maybeReload()
	a.mu.RLock()
	stored := a.stored
	fbUser := a.fallbackUser
	fbPass := a.fallbackPass
	a.mu.RUnlock()

	if stored != nil {
		return verifyStored(stored, user, pass)
	}
	if fbPass == "" {
		return true
	}
	uOK := subtle.ConstantTimeCompare([]byte(user), []byte(fbUser)) == 1
	pOK := subtle.ConstantTimeCompare([]byte(pass), []byte(fbPass)) == 1
	return uOK && pOK
}

func (a *authManager) issueSessionToken() (string, time.Time) {
	user, secret := a.activeUserAndSecret()
	exp := time.Now().Add(sessionTTL)
	payload := base64.RawURLEncoding.EncodeToString([]byte(user + "|" + strconv.FormatInt(exp.Unix(), 10)))
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, exp
}

func (a *authManager) verifySessionToken(token string) bool {
	payload, sigHex, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || payload == "" || sigHex == "" {
		return false
	}
	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	activeUser, secret := a.activeUserAndSecret()
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return false
	}
	user, expStr, ok := strings.Cut(string(raw), "|")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() >= exp {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(user), []byte(activeUser)) == 1
}

func verifyStored(sa *storedAuth, user, pass string) bool {
	salt, err := hex.DecodeString(sa.Salt)
	if err != nil {
		return false
	}
	wantHash, err := hex.DecodeString(sa.Hash)
	if err != nil || len(wantHash) == 0 {
		return false
	}
	gotHash, err := pbkdf2.Key(sha256.New, pass, salt, sa.Iterations, len(wantHash))
	if err != nil {
		return false
	}
	uOK := subtle.ConstantTimeCompare([]byte(user), []byte(sa.Username)) == 1
	pOK := subtle.ConstantTimeCompare(gotHash, wantHash) == 1
	return uOK && pOK
}

func (a *authManager) status() authStatus {
	a.maybeReload()
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.stored != nil {
		ts := a.stored.UpdatedAt
		return authStatus{
			Enabled:   true,
			Username:  a.stored.Username,
			Source:    "file",
			Writable:  a.path != "",
			UpdatedAt: &ts,
		}
	}
	if a.fallbackPass != "" {
		return authStatus{
			Enabled:  true,
			Username: a.fallbackUser,
			Source:   "env",
			Writable: a.path != "",
		}
	}
	return authStatus{
		Enabled:  false,
		Username: a.fallbackUser,
		Source:   "none",
		Writable: a.path != "",
	}
}

func (a *authManager) changePassword(currentPass, newUser, newPass string) (authStatus, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reloadLocked(true)

	curUser := a.fallbackUser
	if a.stored != nil {
		curUser = a.stored.Username
	}
	if a.stored != nil {
		if !verifyStored(a.stored, curUser, currentPass) {
			return authStatus{}, errors.New("当前密码不正确")
		}
	} else if a.fallbackPass != "" {
		if subtle.ConstantTimeCompare([]byte(currentPass), []byte(a.fallbackPass)) != 1 {
			return authStatus{}, errors.New("当前密码不正确")
		}
	}

	user := strings.TrimSpace(newUser)
	if user == "" {
		user = curUser
	}
	if strings.ContainsAny(user, ":\r\n\t ") || len(user) > 64 {
		return authStatus{}, errors.New("用户名不能包含空格或冒号，且长度不超过 64 字符")
	}
	if len(newPass) < minPasswordLen || len(newPass) > maxPasswordLen {
		return authStatus{}, fmt.Errorf("新密码长度须在 %d 到 %d 个字符之间", minPasswordLen, maxPasswordLen)
	}

	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return authStatus{}, fmt.Errorf("生成随机盐失败: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, newPass, salt, pbkdf2Iterations, pbkdf2KeyLen)
	if err != nil {
		return authStatus{}, fmt.Errorf("计算密码哈希失败: %w", err)
	}
	// Rotate the session signing secret so every existing session cookie is immediately invalidated.
	newSecret := make([]byte, sessionSecretLen)
	if _, err := rand.Read(newSecret); err != nil {
		return authStatus{}, fmt.Errorf("生成会话密钥失败: %w", err)
	}

	now := time.Now()
	sa := storedAuth{
		Version:       authFileVersion,
		Username:      user,
		Salt:          hex.EncodeToString(salt),
		Hash:          hex.EncodeToString(dk),
		Iterations:    pbkdf2Iterations,
		SessionSecret: hex.EncodeToString(newSecret),
		UpdatedAt:     now,
	}

	if a.path != "" {
		b, err := json.MarshalIndent(sa, "", "  ") // #nosec G117 -- persists salted PBKDF2 hash and HMAC signing key to local 0600 web_auth.json
		if err != nil {
			return authStatus{}, fmt.Errorf("序列化凭据失败: %w", err)
		}
		if err := internfs.AtomicWriteFile(a.path, append(b, '\n'), 0o600); err != nil {
			return authStatus{}, fmt.Errorf("写入凭据文件失败: %w", err)
		}
		if fi, err := os.Stat(a.path); err == nil {
			a.fileMtime = fi.ModTime()
		}
	}

	a.stored = &sa
	a.storedSecret = newSecret
	a.lastCheck = time.Now()
	return authStatus{
		Enabled:   true,
		Username:  sa.Username,
		Source:    "file",
		Writable:  a.path != "",
		UpdatedAt: &now,
	}, nil
}

func isSecureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, exp time.Time) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- Secure tracks TLS/X-Forwarded-Proto so both HTTPS and LAN HTTP dashboards work
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  exp,
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- matches setSessionCookie so logout works on both HTTPS and LAN HTTP
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r),
	})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	st := s.auth.status()
	authed := s.authorized(r)
	resp := map[string]any{
		"ok":            true,
		"authenticated": authed,
		"auth_enabled":  st.Enabled,
	}
	if authed {
		resp["username"] = st.Username
		resp["source"] = st.Source
	}
	writeJSON(w, http.StatusOK, resp)
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式无效")
		return
	}
	if !s.auth.verify(strings.TrimSpace(req.Username), req.Password) {
		clearSessionCookie(w, r)
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	token, exp := s.auth.issueSessionToken()
	setSessionCookie(w, r, token, exp)
	st := s.auth.status()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"username": st.Username,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
	})
}

func (s *Server) handleGetAuth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"auth": s.auth.status(),
	})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewUsername     string `json:"new_username"`
	NewPassword     string `json:"new_password"`
	ConfirmPassword string `json:"confirm_password"`
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req changePasswordRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式无效: "+err.Error())
		return
	}
	if req.ConfirmPassword != "" && req.NewPassword != req.ConfirmPassword {
		writeError(w, http.StatusBadRequest, "两次输入的新密码不一致")
		return
	}
	st, err := s.auth.changePassword(req.CurrentPassword, req.NewUsername, req.NewPassword)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Force immediate logout by clearing the session cookie (in addition to rotating the secret).
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"relogin_required": true,
		"auth":             st,
		"message":          "管理员账号密码已修改，已强制退出，请使用新凭据重新登录",
	})
}
