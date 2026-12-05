package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

const (
	sharePasswordHeader = "X-Share-Password"
	maxShareDays        = 365
	minSharePassword    = 4
	maxSharePassword    = 72 // bcrypt's input limit
)

type shareRequest struct {
	ExpiresInDays int    `json:"expiresInDays"`
	Password      string `json:"password"`
}

// handleShareConversation mints the conversation's public link. The raw
// token is shown once (201); resharing an already-shared conversation
// answers 200 without it — unrecoverable by design, revoke and re-share
// to rotate. The optional body sets an expiry and a password (stored
// bcrypt-hashed, never returned, and kept out of the audit row).
func (s *Server) handleShareConversation(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	var req shareRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid request body")
			return
		}
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > maxShareDays {
		writeError(w, http.StatusBadRequest, "bad_request", "expiresInDays must be between 0 and 365")
		return
	}
	var opts storage.ShareOptions
	if req.ExpiresInDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
		opts.ExpiresAt = &t
	}
	if req.Password != "" {
		if len(req.Password) < minSharePassword || len(req.Password) > maxSharePassword {
			writeError(w, http.StatusBadRequest, "bad_request", "password must be 4 to 72 characters")
			return
		}
		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not share conversation")
			return
		}
		opts.PasswordHash = hash
	}
	token, hash, err := auth.NewRefreshToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not share conversation")
		return
	}
	created, err := s.deps.Shares.Share(r.Context(), r.PathValue("id"), userID, hash, opts)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "conversation not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not share conversation")
		return
	}
	if created {
		writeJSON(w, http.StatusCreated, map[string]string{"token": token})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"shared": true})
}

func (s *Server) handleUnshareConversation(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if err := s.deps.Shares.Unshare(r.Context(), r.PathValue("id"), userID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "conversation is not shared")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not revoke share")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleShareState(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	st, err := s.deps.Shares.State(r.Context(), r.PathValue("id"), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load share state")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// openShare resolves a public link and enforces its gates: unknown, revoked
// and expired links are all 404; a password-protected link needs the
// X-Share-Password header (wrong guesses are rate-limited per client).
func (s *Server) openShare(w http.ResponseWriter, r *http.Request) (storage.ShareLink, bool) {
	link, err := s.deps.Shares.Resolve(r.Context(), auth.HashRefreshToken(r.PathValue("token")))
	if errors.Is(err, storage.ErrNotFound) || (err == nil && link.Expired(time.Now())) {
		writeError(w, http.StatusNotFound, "not_found", "shared conversation not found")
		return storage.ShareLink{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load shared conversation")
		return storage.ShareLink{}, false
	}
	if link.PasswordHash == "" {
		return link, true
	}
	pw := r.Header.Get(sharePasswordHeader)
	if pw == "" {
		writeError(w, http.StatusForbidden, "password_required", "this link is password protected")
		return storage.ShareLink{}, false
	}
	if !s.allowAuth(w, r, "share-password", "") {
		return storage.ShareLink{}, false
	}
	if auth.CheckPassword(link.PasswordHash, pw) != nil {
		writeError(w, http.StatusForbidden, "invalid_password", "incorrect password")
		return storage.ShareLink{}, false
	}
	return link, true
}

// sharedThread loads a link's visible transcript. Public reads never
// mutate: a NULL leaf is recovered in memory rather than persisted.
func (s *Server) sharedThread(r *http.Request, link storage.ShareLink) (string, []msgDTO, error) {
	conv, err := s.deps.Convos.ByID(r.Context(), link.ConversationID, link.UserID)
	if err != nil {
		return "", nil, err
	}
	msgs, err := s.deps.Msgs.ForConversation(r.Context(), conv.ID, link.UserID)
	if err != nil {
		return "", nil, err
	}
	leaf := ""
	if conv.ActiveLeafID != nil {
		leaf = *conv.ActiveLeafID
	}
	if leaf == "" {
		leaf = latestRowID(msgs)
	}
	return conv.Title, transcriptMessages(msgs, leaf, false, nil), nil
}

// handleGetShared serves a live public thread. No auth, no usage/cost, no
// settings — title and transcript only.
func (s *Server) handleGetShared(w http.ResponseWriter, r *http.Request) {
	link, ok := s.openShare(w, r)
	if !ok {
		return
	}
	title, msgs, err := s.sharedThread(r, link)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "shared conversation not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load shared conversation")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"title": title, "messages": msgs})
}

// handleForkShared copies a shared thread's visible text into a new
// conversation owned by the caller. Tool data, images and usage stay with
// the owner; the same link gates (expiry, password) apply.
func (s *Server) handleForkShared(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	link, ok := s.openShare(w, r)
	if !ok {
		return
	}
	title, msgs, err := s.sharedThread(r, link)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "shared conversation not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load shared conversation")
		return
	}
	turns := make([]importTurn, 0, len(msgs))
	for _, m := range msgs {
		if m.Content != "" && (m.Role == "user" || m.Role == "assistant") {
			turns = append(turns, importTurn{Role: m.Role, Content: m.Content})
		}
	}
	if len(turns) == 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "shared conversation is empty")
		return
	}
	conv, err := s.createImported(r, userID, "Fork of "+title, turns)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not fork conversation")
		return
	}
	writeJSON(w, http.StatusCreated, toConversationDTO(conv))
}
