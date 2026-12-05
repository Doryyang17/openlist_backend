package handles

import (
	"encoding/hex"
	"errors"
	"net/http"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
)

type folderSortRequest struct {
	Path     string `json:"path"`
	Password string `json:"password"`
	OrderBy  string `json:"orderBy"`
	Reverse  *bool  `json:"reverse"`
	Writer   string `json:"writer"`
	Seq      uint64 `json:"seq"`
}

func sortTarget(user *model.User, path string) (string, error) {
	clean, err := cleanAccountPath(path)
	if err != nil {
		return "", err
	}
	// Public sharing is a separate namespace, not relative to the user's root.
	if _, shared := utils.SplitSharePath(clean); shared {
		return "", errors.New("invalid_path")
	}
	return user.JoinPath(clean)
}

func folderSortTarget(c *gin.Context) (*folderSortRequest, string, bool) {
	var req folderSortRequest
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32768)
	if c.ShouldBindJSON(&req) != nil {
		favoriteError(c, 400, "invalid_request")
		return nil, "", false
	}
	user := favoriteUser(c)
	target, err := sortTarget(user, req.Path)
	if err != nil {
		favoriteError(c, 400, "invalid_path")
		return nil, "", false
	}
	if !favoriteAccess(c, user, target, req.Password) {
		return nil, "", false
	}
	return &req, target, true
}

func GetFolderSort(c *gin.Context) {
	_, path, ok := folderSortTarget(c)
	if !ok {
		return
	}
	row, err := db.GetFolderSort(c.Request.Context(), favoriteUser(c).ID, path)
	if err != nil {
		favoriteError(c, 500, "unavailable")
		return
	}
	if row == nil {
		common.SuccessResp(c)
		return
	}
	common.SuccessResp(c, gin.H{"orderBy": row.OrderBy, "reverse": row.Reverse})
}

// Older clients send neither field. Ordered clients send a pair on every mutation.
func (r *folderSortRequest) validWriter() bool {
	if r.Writer == "" {
		return r.Seq == 0
	}
	if len(r.Writer) != 32 || r.Seq == 0 || r.Seq >= 1<<53 {
		return false
	}
	_, err := hex.DecodeString(r.Writer)
	return err == nil
}

func SaveFolderSort(c *gin.Context) {
	req, path, ok := folderSortTarget(c)
	if !ok {
		return
	}
	if !req.validWriter() || (req.OrderBy != "name" && req.OrderBy != "size" && req.OrderBy != "modified") || req.Reverse == nil {
		favoriteError(c, 400, "invalid_sort")
		return
	}
	obj, ok := favoriteObject(c, path)
	if !ok {
		return
	}
	if !obj.IsDir() {
		favoriteError(c, 400, "not_a_folder")
		return
	}
	if err := db.SetFolderSort(c.Request.Context(), favoriteUser(c).ID, path, req.OrderBy, *req.Reverse, req.Writer, req.Seq); err != nil {
		favoriteError(c, 500, "unavailable")
		return
	}
	common.SuccessResp(c)
}

func ResetFolderSort(c *gin.Context) {
	req, path, ok := folderSortTarget(c)
	if !ok {
		return
	}
	if !req.validWriter() {
		favoriteError(c, 400, "invalid_sort")
		return
	}
	if err := db.SetFolderSort(c.Request.Context(), favoriteUser(c).ID, path, "", false, req.Writer, req.Seq); err != nil {
		favoriteError(c, 500, "unavailable")
		return
	}
	common.SuccessResp(c)
}
