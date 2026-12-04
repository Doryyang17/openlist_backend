package db

import (
	"context"
	"errors"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func GetFolderSort(ctx context.Context, owner uint, path string) (*model.FolderSort, error) {
	var row model.FolderSort
	q := db.WithContext(ctx).Where("user_id = ? AND path_key = ? AND path = ?", owner, FavoritePathKey(path), path).Limit(1).Find(&row)
	if q.Error != nil || q.RowsAffected == 0 {
		return nil, q.Error
	}
	return &row, nil
}

// Empty orderBy explicitly removes the preference. Writes and account deletion
// take the same lock so a delayed request cannot recreate an orphan.
func SetFolderSort(ctx context.Context, owner uint, path, orderBy string, reverse bool, writer string, seq uint64) error {
	unlock, err := lockFavoriteWrite(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, owner).Error; err != nil {
			return err
		}
		if user.Disabled || user.IsGuest() {
			return errors.New("folder sort owner unavailable")
		}
		key := FavoritePathKey(path)
		if writer != "" {
			var cursor model.FolderSortCursor
			q := tx.Where("user_id = ? AND path_key = ? AND writer = ?", owner, key, writer).Limit(1).Find(&cursor)
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected > 0 {
				if cursor.Seq >= seq {
					return nil
				}
				if err := tx.Model(&cursor).Update("seq", seq).Error; err != nil {
					return err
				}
			} else {
				// Browser recovery replays only recent unacknowledged actions (one minute).
				if err := tx.Where("user_id = ? AND updated_at < ?", owner, time.Now().Add(-24*time.Hour)).Delete(&model.FolderSortCursor{}).Error; err != nil {
					return err
				}
				cursor = model.FolderSortCursor{UserID: owner, PathKey: key, Writer: writer, Seq: seq}
				if err := tx.Omit("User").Create(&cursor).Error; err != nil {
					return err
				}
			}
		}
		if orderBy == "" {
			return tx.Where("user_id = ? AND path_key = ? AND path = ?", owner, key, path).Delete(&model.FolderSort{}).Error
		}
		row := model.FolderSort{UserID: owner, Path: path, PathKey: key, OrderBy: orderBy, Reverse: reverse}
		return tx.Omit("User").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}, {Name: "path_key"}}, DoUpdates: clause.AssignmentColumns([]string{"order_by", "reverse"})}).Create(&row).Error
	})
}
