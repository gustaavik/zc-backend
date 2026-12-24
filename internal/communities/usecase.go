package communities

import (
	"context"
	"regexp"
	"strings"

	"zencial/internal/core"
)

type Service struct {
	Repo   Repository
	Notify core.Notifier
}

const maxInvites = 50

var slugRe = regexp.MustCompile(`^[a-z0-9-]{3,40}$`)

// reserved addresses are for admins only: the supporters' community, and names someone could use to pose as it.
var reserved = map[string]bool{core.SupporterCommunity: true, "supporters": true, "stoettemedlemmer": true}

func isMod(role string) bool { return role == "owner" || role == "moderator" }

func (s *Service) List(ctx context.Context, viewer string, q ListQuery) ([]Community, error) {
	return s.Repo.List(ctx, viewer, q)
}

func (s *Service) Get(ctx context.Context, viewer, slug string) (Community, error) {
	return s.Repo.Get(ctx, viewer, slug)
}

func (s *Service) Create(ctx context.Context, owner, slug string, f Fields) (Community, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if !slugRe.MatchString(slug) {
		return Community{}, core.Invalid("slug_invalid")
	}
	if f.Name == nil || strings.TrimSpace(*f.Name) == "" {
		return Community{}, core.Invalid("name_invalid")
	}
	if reserved[slug] {
		if admin, err := s.Repo.IsAdmin(ctx, owner); err != nil {
			return Community{}, err
		} else if !admin {
			return Community{}, core.Invalid("slug_reserved")
		}
	}
	if slug == core.SupporterCommunity {
		private := "private"
		f.Visibility = &private
	}
	name := strings.TrimSpace(*f.Name)
	f.Name = &name
	if err := s.Repo.Create(ctx, owner, slug, f); err != nil {
		return Community{}, err
	}
	return s.Repo.Get(ctx, owner, slug)
}

// moderate returns the community id when user moderates it.
func (s *Service) moderate(ctx context.Context, user, slug string) (id, role string, err error) {
	id, role, err = s.Repo.Role(ctx, user, slug)
	if err == nil && !isMod(role) {
		err = core.ErrForbidden
	}
	return
}

func (s *Service) Update(ctx context.Context, user, slug string, f Fields) (Community, error) {
	id, _, err := s.moderate(ctx, user, slug)
	if err != nil {
		return Community{}, err
	}
	if strings.EqualFold(slug, core.SupporterCommunity) {
		f.Visibility = nil // always private
	}
	if err := s.Repo.Update(ctx, id, user, f); err != nil {
		return Community{}, err
	}
	return s.Repo.Get(ctx, user, slug)
}

func (s *Service) Join(ctx context.Context, user, slug string) (Community, error) {
	c, err := s.Repo.Get(ctx, user, slug)
	if err != nil {
		return Community{}, err
	}
	if c.MyRole == nil && !c.CanJoin() {
		return Community{}, core.Invalid("supporters_only")
	}
	if err := s.Repo.Join(ctx, user, slug); err != nil {
		return Community{}, err
	}
	return s.Repo.Get(ctx, user, slug)
}

func (s *Service) Leave(ctx context.Context, user, slug string) (Community, error) {
	id, role, err := s.Repo.Role(ctx, user, slug)
	if err != nil {
		return Community{}, err
	}
	if role == "owner" {
		return Community{}, core.Invalid("owner_cannot_leave")
	}
	if err := s.Repo.Leave(ctx, id, user); err != nil {
		return Community{}, err
	}
	return s.Repo.Get(ctx, user, slug)
}

// Members lists active members; moderators may also list pending requests.
// Who is in a private community is for its members only.
func (s *Service) Members(ctx context.Context, user, slug string, pending bool) ([]Member, error) {
	c, err := s.Repo.Get(ctx, user, slug)
	if err != nil {
		return nil, err
	}
	id, role := c.ID, ""
	if c.MyRole != nil && *c.MyRole != "pending" {
		role = *c.MyRole
	}
	if c.Visibility == "private" && role == "" {
		return nil, core.ErrNotFound
	}
	status := "active"
	if pending {
		if !isMod(role) {
			return nil, core.ErrForbidden
		}
		status = "pending"
	}
	return s.Repo.Members(ctx, id, status)
}

// SetMember approves a pending member and/or sets their role. Only owners can make moderators.
func (s *Service) SetMember(ctx context.Context, user, slug, member, role string) error {
	if role == "" {
		role = "member"
	}
	id, myRole, err := s.moderate(ctx, user, slug)
	if err != nil {
		return err
	}
	if (role != "member" && myRole != "owner") || role == "owner" {
		return core.ErrForbidden
	}
	return s.Repo.SetMember(ctx, id, member, role, myRole)
}

func (s *Service) Kick(ctx context.Context, user, slug, member string) error {
	id, role, err := s.moderate(ctx, user, slug)
	if err != nil {
		return err
	}
	return s.Repo.Kick(ctx, id, member, role)
}

// inviter returns the community id when user may invite to it.
func (s *Service) inviter(ctx context.Context, user, slug string) (string, error) {
	c, err := s.Repo.Get(ctx, user, slug)
	if err == nil && !c.CanInvite() {
		err = core.ErrForbidden
	}
	return c.ID, err
}

func (s *Service) Candidates(ctx context.Context, user, slug string) ([]Candidate, error) {
	id, err := s.inviter(ctx, user, slug)
	if err != nil {
		return nil, err
	}
	return s.Repo.Candidates(ctx, id, user)
}

// Invite reaches the user's friends. Each new invitee is notified.
func (s *Service) Invite(ctx context.Context, user, slug string, users []string) ([]Candidate, error) {
	if len(users) == 0 || len(users) > maxInvites {
		return nil, core.Invalid("invite_count")
	}
	id, err := s.inviter(ctx, user, slug)
	if err != nil {
		return nil, err
	}
	added, err := s.Repo.Invite(ctx, id, user, users)
	if err != nil {
		return nil, err
	}
	for _, u := range added {
		s.Notify.Notify(ctx, u, user, "community_invite", "community", id)
	}
	return s.Repo.Candidates(ctx, id, user)
}

// Uninvite is open to anyone for their own invites, also after losing the right to send new ones.
func (s *Service) Uninvite(ctx context.Context, user, slug, invitee string) error {
	id, _, err := s.Repo.Role(ctx, user, slug)
	if err != nil {
		return err
	}
	return s.Repo.Uninvite(ctx, id, user, invitee)
}
