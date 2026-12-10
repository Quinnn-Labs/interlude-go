package interlude

import (
	"context"
	"net/http"
	"time"
)

// Org is an organization of your app's users. Role is the user's own role
// (owner, admin, member); empty for the project, acting with the API key.
type Org struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// OrgMember is one person in an organization.
type OrgMember struct {
	UserID      string    `json:"user_id"`
	Role        string    `json:"role"`
	Email       *string   `json:"email"`
	DisplayName *string   `json:"display_name"`
	JoinedAt    time.Time `json:"joined_at"`
}

// OrgInvite is a pending invite. OrgName is set on the invitee's own list;
// Email on the organization's.
type OrgInvite struct {
	ID        string    `json:"id"`
	OrgID     string    `json:"org_id"`
	OrgName   string    `json:"org_name"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Orgs is organizations for your app's users: Client.Orgs acts as the
// project and sees every one; UserScope.Orgs acts as one user, who sees their
// own and changes what their role allows.
type Orgs struct {
	t     *transport
	creds func() credentials
	base  string
	err   error
}

// Orgs returns organizations, as the project.
func (c *Client) Orgs() *Orgs {
	projectID, err := c.requireProjectID("Orgs")
	return &Orgs{t: c.t, creds: c.serverCredentials, base: "/projects/" + segment(projectID), err: err}
}

// Orgs returns organizations, as this user.
func (u *UserScope) Orgs() *Orgs {
	projectID, err := u.c.requireProjectID("Orgs")
	if err == nil {
		_, err = u.c.requirePublishableKey("AsUser")
	}
	if err == nil && u.accessToken == "" {
		err = sdkError("access_token_required", "an end-user access token is required")
	}
	creds := credentials{publishableKey: u.c.publishableKey, tokens: staticToken(u.accessToken)}
	return &Orgs{t: u.c.t, creds: func() credentials { return creds }, base: "/projects/" + segment(projectID), err: err}
}

func (o *Orgs) do(ctx context.Context, method, path string, body, v any) error {
	if o.err != nil {
		return o.err
	}
	return o.t.do(ctx, o.creds(), request{method: method, path: o.base + path, body: body}, v)
}

// Create makes an organization. As a user, they own it; as the project,
// ownerID names the end user who will ("" otherwise).
func (o *Orgs) Create(ctx context.Context, name, ownerID string) (*Org, error) {
	body := map[string]string{"name": name}
	if ownerID != "" {
		body["owner_id"] = ownerID
	}
	var out Org
	return &out, o.do(ctx, http.MethodPost, "/orgs", body, &out)
}

// List returns the user's organizations (all of them, for the project).
func (o *Orgs) List(ctx context.Context) ([]Org, error) {
	var out []Org
	return out, o.do(ctx, http.MethodGet, "/orgs", nil, &out)
}

// Get returns one organization.
func (o *Orgs) Get(ctx context.Context, id string) (*Org, error) {
	var out Org
	return &out, o.do(ctx, http.MethodGet, "/orgs/"+segment(id), nil, &out)
}

// Rename changes an organization's name. Owners and admins.
func (o *Orgs) Rename(ctx context.Context, id, name string) (*Org, error) {
	var out Org
	return &out, o.do(ctx, http.MethodPatch, "/orgs/"+segment(id), map[string]string{"name": name}, &out)
}

// Delete removes an organization. Owners only. Rows naming it stay.
func (o *Orgs) Delete(ctx context.Context, id string) error {
	return o.do(ctx, http.MethodDelete, "/orgs/"+segment(id), nil, nil)
}

// Members lists an organization's members.
func (o *Orgs) Members(ctx context.Context, id string) ([]OrgMember, error) {
	var out []OrgMember
	return out, o.do(ctx, http.MethodGet, "/orgs/"+segment(id)+"/members", nil, &out)
}

// SetRole changes a member's role.
func (o *Orgs) SetRole(ctx context.Context, id, userID, role string) error {
	return o.do(ctx, http.MethodPatch, "/orgs/"+segment(id)+"/members/"+segment(userID), map[string]string{"role": role}, nil)
}

// RemoveMember removes a member; a user removing themselves leaves.
func (o *Orgs) RemoveMember(ctx context.Context, id, userID string) error {
	return o.do(ctx, http.MethodDelete, "/orgs/"+segment(id)+"/members/"+segment(userID), nil, nil)
}

// Invite invites an address. Interlude sends no email: tell them yourself.
func (o *Orgs) Invite(ctx context.Context, id, email, role string) (*OrgInvite, error) {
	var out OrgInvite
	return &out, o.do(ctx, http.MethodPost, "/orgs/"+segment(id)+"/invites", map[string]string{"email": email, "role": role}, &out)
}

// Invites lists an organization's pending invites. Owners and admins.
func (o *Orgs) Invites(ctx context.Context, id string) ([]OrgInvite, error) {
	var out []OrgInvite
	return out, o.do(ctx, http.MethodGet, "/orgs/"+segment(id)+"/invites", nil, &out)
}

// RevokeInvite withdraws an invite.
func (o *Orgs) RevokeInvite(ctx context.Context, id, inviteID string) error {
	return o.do(ctx, http.MethodDelete, "/orgs/"+segment(id)+"/invites/"+segment(inviteID), nil, nil)
}

// MyInvites lists the user's pending invites, addressed to their verified email.
func (o *Orgs) MyInvites(ctx context.Context) ([]OrgInvite, error) {
	var out []OrgInvite
	return out, o.do(ctx, http.MethodGet, "/org-invites", nil, &out)
}

// AcceptInvite accepts an invite and returns the organization joined.
func (o *Orgs) AcceptInvite(ctx context.Context, inviteID string) (*Org, error) {
	var out Org
	return &out, o.do(ctx, http.MethodPost, "/org-invites/"+segment(inviteID)+"/accept", nil, &out)
}

// DeclineInvite declines an invite.
func (o *Orgs) DeclineInvite(ctx context.Context, inviteID string) error {
	return o.do(ctx, http.MethodDelete, "/org-invites/"+segment(inviteID), nil, nil)
}
