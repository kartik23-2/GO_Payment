package auth

import (
	"errors"

	"github.com/google/uuid"
)

// ErrForbidden indicates the authenticated actor is not authorized for the target resource.
var ErrForbidden = errors.New("actor is not authorized for this account")

// CanOperateAccount verifies whether an actor is allowed to debit/manage an account.
func CanOperateAccount(actor Actor, ownerID *uuid.UUID) bool {
	if actor.HasAnyRole(RoleAdmin, RoleSystemWorker) {
		return true
	}
	if !actor.HasAnyRole(RoleCustomer, RoleMerchant) {
		return false
	}
	if ownerID == nil {
		return false
	}
	return *ownerID == actor.UserID
}

// CanViewAccount verifies whether an actor may read metadata, balance, or entries for an account.
func CanViewAccount(actor Actor, ownerID *uuid.UUID) bool {
	if actor.HasAnyRole(RoleAdmin, RoleSystemWorker, RoleReviewer) {
		return true
	}
	return CanOperateAccount(actor, ownerID)
}
