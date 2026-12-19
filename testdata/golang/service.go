package service

import "fmt"

type Store interface {
	Load(id string) string
}

type Manager struct {
	store Store
}

func NewManager(s Store) *Manager {
	return &Manager{store: s}
}

func (m *Manager) Greet(id string) string {
	return fmt.Sprintf("hello %s", m.store.Load(id))
}
