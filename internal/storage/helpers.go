package storage

import (
	"database/sql"
	"time"
)

// nullTime сканирует nullable DATETIME в *time.Time.
func nullTime(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *t, Valid: true}
}

// ptrTime конвертирует sql.NullTime в *time.Time.
func ptrTime(nt sql.NullTime) *time.Time {
	if !nt.Valid {
		return nil
	}
	t := nt.Time.UTC()
	return &t
}

// nullString конвертирует *string в sql.NullString.
func nullString(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *s, Valid: true}
}

// ptrString конвертирует sql.NullString в *string.
func ptrString(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

// nullInt64 конвертирует *int в sql.NullInt64.
func nullInt64(v *int) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*v), Valid: true}
}

// ptrInt конвертирует sql.NullInt64 в *int.
func ptrInt(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

// boolToInt — BOOL в INTEGER.
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// intToBool — INTEGER в BOOL.
func intToBool(v int64) bool { return v != 0 }
