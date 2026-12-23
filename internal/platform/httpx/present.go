package httpx

import "zencial/internal/core"

// User is the JSON for a core.UserRef, the same everywhere a user is embedded.
type User struct {
	ID          string  `json:"id"`
	Handle      string  `json:"handle"`
	DisplayName string  `json:"display_name"`
	AvatarID    *string `json:"avatar_id"`
	Verified    bool    `json:"verified"`
	Supporter   bool    `json:"supporter"`
}

func UserOf(u core.UserRef) User {
	return User{u.ID, u.Handle, u.DisplayName, u.AvatarID, u.Verified, u.Supporter}
}

// UserOrNil renders a user that may be gone (deleted accounts) as null.
func UserOrNil(u *core.UserRef) *User {
	if u == nil {
		return nil
	}
	j := UserOf(*u)
	return &j
}

type Media struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Width  *int   `json:"width"`
	Height *int   `json:"height"`
}

func MediaOf(m core.MediaRef) Media { return Media{m.ID, m.Kind, m.Status, m.Width, m.Height} }

// Map converts a slice for JSON, giving [] rather than null when empty.
func Map[T, J any](in []T, f func(T) J) []J {
	out := make([]J, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}

func MediaList(m []core.MediaRef) []Media { return Map(m, MediaOf) }
func Users(u []core.UserRef) []User       { return Map(u, UserOf) }
