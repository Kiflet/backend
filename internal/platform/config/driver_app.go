package config

import (
	"fmt"
	"os"

	"github.com/kiflet/backend/internal/platform/appversion"
)

// DriverApp is what the server tells the driver app.
type DriverApp struct {
	// Minimum is the oldest driver app the server takes, for each platform,
	// and Recommended the one it suggests updating to.
	Minimum     appversion.ByPlatform
	Recommended appversion.ByPlatform
	Map         Map
}

// Map is where the driver app gets its map.
type Map struct {
	// TileURL and TileAttribution are the PWA's.
	TileURL         string
	TileAttribution string
	// StyleURL and StyleDarkURL are the MapLibre styles the driver app draws
	// its map in, by day and by night: the platform's own tiles once they are
	// served (ROADMAP). Unset, the app shows distance and direction.
	StyleURL     string
	StyleDarkURL string
}

// openStreetMap is the credit its tiles ask for.
const openStreetMap = `&copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a> contributors`

func loadDriverApp(c *Config) (err error) {
	a := &c.DriverApp
	a.Map = Map{
		TileURL:         text("MAP_TILE_URL", "https://tile.openstreetmap.org/{z}/{x}/{y}.png"),
		TileAttribution: text("MAP_TILE_ATTRIBUTION", openStreetMap),
		StyleURL:        text("MAP_STYLE_URL", ""),
		StyleDarkURL:    text("MAP_STYLE_DARK_URL", ""),
	}
	if a.Minimum, err = appversion.Parse(os.Getenv("DRIVER_APP_MINIMUM")); err != nil {
		return fmt.Errorf("DRIVER_APP_MINIMUM: %w", err)
	}
	if a.Recommended, err = appversion.Parse(os.Getenv("DRIVER_APP_RECOMMENDED")); err != nil {
		return fmt.Errorf("DRIVER_APP_RECOMMENDED: %w", err)
	}
	for platform, version := range a.Recommended {
		if a.Minimum.Below(platform, version) {
			return fmt.Errorf("DRIVER_APP_RECOMMENDED (%s %s) is older than DRIVER_APP_MINIMUM", platform, version)
		}
	}
	return nil
}
