// Phone images: PostgreSQL data layer for the phone_images table
// (migrations/002_images.sql). One row per stored variant; the storage
// key (image_key) is unique across all variants of all models.
package store

import (
	"database/sql"
	"fmt"
)

// PhoneImage is one stored image variant for a model.
type PhoneImage struct {
	ID        int
	ModelID   int
	Key       string // storage key, e.g. "large/samsung-galaxy-a56-5g.webp"
	SortOrder int
	IsPrimary bool
	Colour    string
	AltText   string
	SourceURL string
	Width     *int // nil when unknown
	Height    *int // nil when unknown
}

func scanPhoneImage(r interface{ Scan(...any) error }) (PhoneImage, error) {
	var img PhoneImage
	var w, h sql.NullInt64
	err := r.Scan(&img.ID, &img.ModelID, &img.Key, &img.SortOrder, &img.IsPrimary,
		&img.Colour, &img.AltText, &img.SourceURL, &w, &h)
	if err != nil {
		return img, err
	}
	if w.Valid {
		v := int(w.Int64)
		img.Width = &v
	}
	if h.Valid {
		v := int(h.Int64)
		img.Height = &v
	}
	return img, nil
}

const phoneImageCols = `id, model_id, image_key, sort_order, is_primary,
	colour, alt_text, source_url, width, height`

// ImagesForModel returns all image rows for a model, in display order.
func (s *Store) ImagesForModel(modelID int) ([]PhoneImage, error) {
	rows, err := s.DB.Query(`SELECT `+phoneImageCols+` FROM phone_images
		WHERE model_id=$1 ORDER BY sort_order, id`, modelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PhoneImage
	for rows.Next() {
		img, err := scanPhoneImage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, img)
	}
	return out, rows.Err()
}

// AddImage inserts one image row. The new image is appended at the end of
// the model's sort order. When primary is true, every other image of the
// model loses primary first (the partial unique index on
// phone_images(model_id) WHERE is_primary is the backstop).
func (s *Store) AddImage(modelID int, key, colour, alt, source string, width, height int, primary bool) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if primary {
		if _, err := tx.Exec(`UPDATE phone_images SET is_primary=FALSE WHERE model_id=$1`, modelID); err != nil {
			return err
		}
	}
	w := sql.NullInt64{Int64: int64(width), Valid: width > 0}
	h := sql.NullInt64{Int64: int64(height), Valid: height > 0}
	_, err = tx.Exec(`INSERT INTO phone_images
		(model_id, image_key, sort_order, is_primary, colour, alt_text, source_url, width, height)
		VALUES ($1,$2,COALESCE((SELECT max(sort_order) FROM phone_images WHERE model_id=$1),-1)+1,$3,$4,$5,$6,$7,$8)`,
		modelID, key, primary, colour, alt, source, w, h)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// SetPrimary makes one image the model's primary and clears the others.
// It errors when the image does not belong to the model.
func (s *Store) SetPrimary(imageID, modelID int) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE phone_images SET is_primary=FALSE WHERE model_id=$1`, modelID); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE phone_images SET is_primary=TRUE WHERE id=$1 AND model_id=$2`, imageID, modelID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("image %d not found for model %d", imageID, modelID)
	}
	return tx.Commit()
}

// ReorderImage moves one image to a new sort position. It sets the row's
// sort_order directly; neighbouring rows are not renumbered, so callers
// that need a gapless sequence should renumber after a drag-and-drop.
func (s *Store) ReorderImage(imageID, modelID, newOrder int) error {
	res, err := s.DB.Exec(`UPDATE phone_images SET sort_order=$1 WHERE id=$2 AND model_id=$3`,
		newOrder, imageID, modelID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("image %d not found for model %d", imageID, modelID)
	}
	return nil
}

// DeleteImage removes the DB row and returns its storage key, so the
// caller can delete the object from R2 / local storage afterwards.
func (s *Store) DeleteImage(imageID int) (key string, err error) {
	err = s.DB.QueryRow(`DELETE FROM phone_images WHERE id=$1 RETURNING image_key`, imageID).Scan(&key)
	return key, err
}

// ImageCounts reports image coverage across models, for admin reporting:
// models with >=1 image, models with >=2 images, models with no image.
func (s *Store) ImageCounts() (withImages, with2plus, zero int, err error) {
	err = s.DB.QueryRow(`SELECT
		(SELECT count(*) FROM (SELECT model_id FROM phone_images GROUP BY model_id) t),
		(SELECT count(*) FROM (SELECT model_id FROM phone_images GROUP BY model_id HAVING count(*) >= 2) t),
		(SELECT count(*) FROM models m WHERE NOT EXISTS (SELECT 1 FROM phone_images i WHERE i.model_id = m.id))`).
		Scan(&withImages, &with2plus, &zero)
	return withImages, with2plus, zero, err
}
