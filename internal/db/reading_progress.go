package db

import (
	"context"
	"errors"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrReadingConflict = errors.New("reading progress revision conflict")

func GetReadingProgress(ctx context.Context, owner uint, path string) (*model.ReadingProgress, error) {
	var row model.ReadingProgress
	err := db.WithContext(ctx).Where("user_id = ? AND path_key = ? AND path = ?", owner, FavoritePathKey(path), path).Take(&row).Error
	return &row, err
}

func SaveReadingProgress(ctx context.Context, row *model.ReadingProgress, expected uint64) error {
	unlock, err := lockFavoriteWrite(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var owner model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&owner, row.UserID).Error; err != nil {
			return err
		}
		if owner.Disabled || owner.IsGuest() {
			return errors.New("reading progress owner unavailable")
		}
		row.PathKey = FavoritePathKey(row.Path)
		var prev model.ReadingProgress
		err := tx.Where("user_id = ? AND path_key = ?", row.UserID, row.PathKey).Take(&prev).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if expected != 0 {
				return ErrReadingConflict
			}
			row.Revision = 1
			return tx.Omit("User").Create(row).Error
		}
		if err != nil {
			return err
		}

		// A final keepalive can arrive on either side of the autosave it supersedes.
		// Only a newer sample from that exact batch and source may advance its CAS.
		sameBatch := row.WriteBatch != "" && row.WriteBatch == prev.WriteBatch
		if prev.Path != row.Path || (sameBatch && (row.SourceVersion != prev.SourceVersion || row.WriteSeq <= prev.WriteSeq)) ||
			(expected != prev.Revision && !(sameBatch && expected < prev.Revision)) {
			return ErrReadingConflict
		}
		row.Revision = prev.Revision + 1
		result := tx.Model(&model.ReadingProgress{}).Where("id = ? AND user_id = ? AND revision = ?", prev.ID, row.UserID, prev.Revision).
			Updates(map[string]any{"encoding": row.Encoding, "char_offset": row.CharOffset, "source_version": row.SourceVersion, "revision": row.Revision, "write_batch": row.WriteBatch, "write_seq": row.WriteSeq})

		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrReadingConflict
		}
		return nil
	})
}
