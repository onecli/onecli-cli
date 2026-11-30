package main

import "github.com/onecli/onecli-cli/internal/api"

type managerVault struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Slug       *string `json:"slug"`
	Personal   bool    `json:"personal"`
	ItemCount  int     `json:"item_count"`
	AgentCount int     `json:"agent_count"`
	CreatedAt  string  `json:"created_at"`
	LastUsedAt *string `json:"last_used_at"`
}

type managerAgentCreator struct {
	Via     string  `json:"via"`
	Person  *string `json:"person"`
	KeyName *string `json:"key_name"`
}

type managerAgent struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	VaultID    string               `json:"vault_id"`
	Runtime    *string              `json:"runtime"`
	Provider   *string              `json:"provider"`
	Status     string               `json:"status"`
	CreatedAt  string               `json:"created_at"`
	ExpiresAt  *string              `json:"expires_at"`
	LastSeenAt *string              `json:"last_seen_at"`
	CreatedBy  *managerAgentCreator `json:"created_by"`
}

type managerToken struct {
	ID        string  `json:"id"`
	VaultID   string  `json:"vault_id"`
	Name      *string `json:"name"`
	Provider  *string `json:"provider"`
	CreatedAt string  `json:"created_at"`
	ExpiresAt string  `json:"expires_at"`
}

type managerCreatedToken struct {
	managerToken
	ConnectToken   string `json:"connect_token"`
	ConnectCommand string `json:"connect_command"`
	InstallCommand string `json:"install_command"`
}

type managerDeleted struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

func managerVaultOutput(v api.ManagedVault) managerVault {
	return managerVault{ID: v.ID, Name: v.Name, Slug: v.Slug, Personal: v.Personal, ItemCount: v.ItemCount, AgentCount: v.AgentCount, CreatedAt: v.CreatedAt, LastUsedAt: v.LastUsedAt}
}

func managerAgentOutput(a api.ManagedAgent) managerAgent {
	var creator *managerAgentCreator
	if a.CreatedBy != nil {
		creator = &managerAgentCreator{Via: a.CreatedBy.Via, Person: a.CreatedBy.Person, KeyName: a.CreatedBy.KeyName}
	}
	return managerAgent{ID: a.ID, Name: a.Name, VaultID: a.VaultID, Runtime: a.Runtime, Provider: a.Provider, Status: a.Status, CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, LastSeenAt: a.LastSeenAt, CreatedBy: creator}
}

func managerTokenOutput(t api.ManagedConnectToken) managerToken {
	return managerToken{ID: t.ID, VaultID: t.VaultID, Name: t.Name, Provider: t.Provider, CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt}
}
