package app

import (
	"log/slog"
	"time"

	dataapp "github.com/kiflet/backend/internal/modules/data/app"
	datahttp "github.com/kiflet/backend/internal/modules/data/http"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/storage"
)

// dataModule is what is done with everything that a company holds: taking a copy of it away,
// and removing it.
type dataModule struct {
	people     *dataapp.People
	keeping    *dataapp.Keeping
	operations *datahttp.Handler
}

// newData makes the data module. Each of the others removes its own part.
func newData(
	cfg *config.Config, pool *database.Pool, mods modules, files storage.Storage, log *slog.Logger,
) dataModule {
	log = component(log, "data")
	return dataModule{
		people: dataapp.NewPeople(dataapp.PeopleDeps{
			DB: pool, Accounts: mods.users, Sessions: mods.sessions,
			Names:  []dataapp.Named{mods.shipments, mods.tickets},
			Phones: []dataapp.Phones{mods.phones, mods.pushes},
			Texts:  mods.texts, Emails: mods.emails, Audit: mods.audit,
		}),
		keeping: dataapp.NewKeeping(dataapp.KeepingDeps{
			DB: pool, Loads: mods.shipments, Deliveries: mods.proofs, Texts: mods.texts, Files: files, Log: log,
		}),
		operations: datahttp.New(datahttp.Deps{
			Exports: dataapp.NewExports(dataapp.ExportsDeps{
				DB: pool, Companies: mods.companies, Files: files, Audit: mods.audit, Now: time.Now,
			}),
			Companies: dataapp.NewCompanies(dataapp.CompaniesDeps{
				DB: pool, Companies: mods.companies, Loads: mods.shipments, Deliveries: mods.proofs,
				Uploads: mods.uploads, Invoices: mods.billing.operator, Audit: mods.audit, Files: files, Log: log,
			}),
			Product: cfg.AppName, Zone: cfg.Timezone, KeptDays: cfg.RetainShipmentDays, Log: log,
		}),
	}
}
