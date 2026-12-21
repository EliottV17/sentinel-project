package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// User handlers (task T3). POST /users is public and throttled ("auth" 5/60 s);
// GET /users/me runs behind authenticate, so currentUser(r) is the caller.

const (
	emailTakenMessage    = "Email already registered"
	usernameTakenMessage = "Username already taken"
)

// userResponse is UserResponseDto: the user without its password.
type userResponse struct {
	ID          int32     `json:"id"`
	Name        string    `json:"name"`
	LastName    string    `json:"last_name"`
	Username    string    `json:"username"`
	Email       string    `json:"email"`
	Phonenumber *string   `json:"phonenumber"`
	Status      string    `json:"status"`
	IsActive    bool      `json:"is_active"`
	IsDemo      bool      `json:"is_demo"`
	CreatedAt   Timestamp `json:"created_at"`
	UpdatedAt   Timestamp `json:"updated_at"`
}

func newUserResponse(u store.User) userResponse {
	status := "Active"
	if u.Status != nil {
		status = *u.Status
	}
	return userResponse{
		ID: u.ID, Name: u.Name, LastName: u.LastName, Username: u.Username, Email: u.Email,
		Phonenumber: u.Phonenumber, Status: status, IsActive: u.IsActive, IsDemo: u.IsDemo,
		CreatedAt: Timestamp(u.CreatedAt), UpdatedAt: Timestamp(u.UpdatedAt),
	}
}

var alphanumeric = regexp.MustCompile(`^[a-zA-Z0-9]+$`)

// lettersAndDigits is /^(?=.*[A-Za-z])(?=.*\d).+$/: a non-empty single line (no JS line
// terminator) with at least one ASCII letter and one ASCII digit.
func lettersAndDigits(value any) bool {
	s, ok := value.(string)
	if !ok || s == "" || strings.ContainsAny(s, "\n\r\u2028\u2029") {
		return false
	}
	return strings.ContainsAny(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz") &&
		strings.ContainsAny(s, "0123456789")
}

// POST /api/v1/users
func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	body := bodyFrom(r)
	v := validate(body, "name", "last_name", "username", "email", "password", "phonenumber")
	v.required("name", isString(), notEmpty())
	v.required("last_name", isString(), notEmpty())
	v.required("username", isString(), minLength(3), maxLength(20),
		matches(alphanumeric, "Username must be alphanumeric"))
	v.required("email", isEmail())
	v.required("password", isString(), minLength(8),
		check(lettersAndDigits, "Password must contain both letters and numbers"))
	v.optional("phonenumber", isString())
	if v.failed() {
		writeValidationErrors(w, v.messages)
		return
	}
	params := store.CreateUserParams{}
	params.Name, _ = stringValue(body, "name")
	params.LastName, _ = stringValue(body, "last_name")
	params.Username, _ = stringValue(body, "username")
	params.Email, _ = stringValue(body, "email")
	password, _ := stringValue(body, "password")
	if phone, ok := stringValue(body, "phonenumber"); ok {
		params.Phonenumber = &phone
	}

	ctx := r.Context()
	if message, err := s.registrationConflict(ctx, params.Email, params.Username); err != nil {
		writeRequestError(w, r, err)
		return
	} else if message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}
	hash, err := auth.HashPasswordContext(ctx, password)
	if err != nil {
		writeRequestError(w, r, err)
		return
	}
	params.Password = hash
	user, err := s.queries.CreateUser(ctx, params)
	if err != nil {
		// A concurrent registration won the race between the checks and the insert: answer
		// like the checks would have, email first.
		if message := duplicateUserMessage(err); message != "" {
			if recheck, recheckErr := s.registrationConflict(ctx, params.Email, params.Username); recheckErr == nil && recheck != "" {
				message = recheck
			}
			writeError(w, http.StatusBadRequest, message)
			return
		}
		writeRequestError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, newUserResponse(user))
}

// registrationConflict checks the email first, then the username.
func (s *Server) registrationConflict(ctx context.Context, email, username string) (string, error) {
	if _, err := s.queries.GetUserByEmail(ctx, email); err == nil {
		return emailTakenMessage, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if _, err := s.queries.GetUserByUsername(ctx, username); err == nil {
		return usernameTakenMessage, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	return "", nil
}

// duplicateUserMessage maps a unique violation on users to the registration message;
// other errors map to "".
func duplicateUserMessage(err error) string {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return ""
	}
	if pgErr.ConstraintName == "ix_users_username" {
		return usernameTakenMessage
	}
	return emailTakenMessage
}

// GET /api/v1/users/me
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, newUserResponse(currentUser(r)))
}
