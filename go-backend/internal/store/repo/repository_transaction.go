package repo

import "gorm.io/gorm"

func (r *Repository) WithTx(tx *gorm.DB) *Repository {
	return &Repository{db: tx, dbPath: r.dbPath}
}

func (r *Repository) Transaction(fn func(*Repository) error) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		return fn(r.WithTx(tx))
	})
}
