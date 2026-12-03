package model

import "time"

// ReadingProgress is an account bookmark in the decoded source (UTF-16 code units).
type ReadingProgress struct {
	ID            uint   `gorm:"primaryKey"`
	UserID        uint   `gorm:"not null;uniqueIndex:,composite:owner_path,priority:1"`
	PathKey       string `gorm:"size:64;not null;uniqueIndex:,composite:owner_path,priority:2"`
	Path          string `gorm:"type:text;not null"`
	SourceVersion string `gorm:"size:64;not null"`
	Encoding      string `gorm:"size:32;not null"`
	CharOffset    int64  `gorm:"not null"`
	Revision      uint64 `gorm:"not null"`
	// Only related in-flight saves share a batch; it is never returned by GET.
	WriteBatch string `gorm:"size:32" json:"-"`
	WriteSeq   uint64 `json:"-"`
	UpdatedAt  time.Time
	User       User `gorm:"constraint:OnDelete:CASCADE"`
}
