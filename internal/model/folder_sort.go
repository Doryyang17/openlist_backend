package model

import "time"

// FolderSort is a personal display preference for a canonical virtual directory.
type FolderSort struct {
	ID      uint   `gorm:"primaryKey"`
	UserID  uint   `gorm:"not null;uniqueIndex:,composite:owner_path,priority:1"`
	PathKey string `gorm:"size:64;not null;uniqueIndex:,composite:owner_path,priority:2"`
	Path    string `gorm:"type:text;not null"`
	OrderBy string `gorm:"size:16;not null"`
	Reverse bool   `gorm:"not null"`
	User    User   `gorm:"constraint:OnDelete:CASCADE"`
}

// Short-lived per-writer acknowledgements are separate from the preference:
// an older keepalive must not resurrect a reset, even after another device writes.
type FolderSortCursor struct {
	ID        uint      `gorm:"primaryKey"`
	UserID    uint      `gorm:"not null;uniqueIndex:,composite:owner_path_writer,priority:1"`
	PathKey   string    `gorm:"size:64;not null;uniqueIndex:,composite:owner_path_writer,priority:2"`
	Writer    string    `gorm:"size:32;not null;uniqueIndex:,composite:owner_path_writer,priority:3"`
	Seq       uint64    `gorm:"not null"`
	UpdatedAt time.Time `gorm:"index"`
	User      User      `gorm:"constraint:OnDelete:CASCADE"`
}
