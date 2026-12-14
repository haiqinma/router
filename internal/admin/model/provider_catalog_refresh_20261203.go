package model

import "gorm.io/gorm"

func refreshGoogleGeminiCatalogWithDB(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		// Google now serves the 2.5 aliases at replacement model rates. Remove
		// historical migration-owned cache conditions before inserting new rates.
		if err := tx.Where(
			"provider = ? AND model IN ? AND component = ? AND source = ?",
			"google", []string{"gemini-2.5-pro", "gemini-2.5-flash"}, ProviderModelPriceComponentTextCacheRead, "migration",
		).Delete(&ProviderModelPriceComponent{}).Error; err != nil {
			return err
		}
		return upsertProviderMigrationProvidersWithDB(tx, "google")
	})
}
