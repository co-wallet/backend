package model

import "time"

type MCPScope string

const MCPScopeRead MCPScope = "read"

type MCPConnection struct {
	ID        string
	UserID    string
	Name      string
	Scope     MCPScope
	CreatedAt time.Time
	RevokedAt *time.Time
}
