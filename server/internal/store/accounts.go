package store

import "time"

// UserChange is what a UserPatch does to one user, worked out the same way
// by every engine.
type UserChange struct {
	// LeavesAdmins is true when the user is an enabled administrator and
	// the patch demotes or disables it. The engine then refuses the patch
	// when no other enabled administrator exists.
	LeavesAdmins bool
	// RevokeSessions is true when the patch changes the password or the
	// role, or disables the user.
	RevokeSessions bool
	// RevokeTokens is true when the patch disables the user. A disabled
	// owner's API tokens never work again, even if the user is enabled
	// later.
	RevokeTokens bool
}

// PlanUserChange compares a patch with the user's current state.
func PlanUserChange(cur User, p UserPatch) UserChange {
	roleChanged := p.Role != nil && *p.Role != cur.Role
	disabling := p.Disabled != nil && *p.Disabled && !cur.Disabled
	enabledAdmin := cur.Role == RoleAdmin && !cur.Disabled
	return UserChange{
		LeavesAdmins:   enabledAdmin && (roleChanged || disabling),
		RevokeSessions: p.PasswordHash != nil || roleChanged || disabling,
		RevokeTokens:   disabling,
	}
}

// NewSessionRecord is the session Sessions.Create stores for in: a new
// public ID, the web kind when none is given, times in UTC to the
// microsecond and last seen at creation.
func NewSessionRecord(in NewSession) Session {
	kind := in.Kind
	if kind == "" {
		kind = SessionWeb
	}
	created := in.CreatedAt.UTC().Truncate(time.Microsecond)
	return Session{
		ID: NewID("ses_"), UserID: in.UserID, Kind: kind, DeviceLabel: in.DeviceLabel,
		CreatedAt: created, LastSeenAt: created,
		IdleExpiresAt:     in.IdleExpiresAt.UTC().Truncate(time.Microsecond),
		AbsoluteExpiresAt: in.AbsoluteExpiresAt.UTC().Truncate(time.Microsecond),
		IPPrefix:          in.IPPrefix, UserAgent: in.UserAgent,
	}
}
