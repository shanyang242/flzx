package repo

import "gorm.io/gorm"

func (r *Repository) WithTx(tx *gorm.DB) *Repository {
	if r == nil {
		return &Repository{db: tx}
	}
	return &Repository{db: tx, dbPath: r.dbPath}
}

func (r *Repository) Transaction(fn func(*Repository) error) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		return fn(r.WithTx(tx))
	})
}
