// Command price-list-manager keeps price lists by channel, has them approved,
// and tells which price applies to a channel, a date and a quantity.
package main

import (
	"log"

	"zenvosoft.com/price-list-manager/internal/domain"
	"zenvosoft.com/price-list-manager/internal/handlers"
	"zenvosoft.com/price-list-manager/internal/platform/auth"
	"zenvosoft.com/price-list-manager/internal/platform/web"
	"zenvosoft.com/price-list-manager/ui"
)

func main() {
	app, err := web.New(web.Config{
		Name:    "Price List Manager",
		Tagline: "The right price for every channel and date",
		Accent:  "#0b6e4f",
		Port:    8142,
		RoleNames: map[string]string{
			auth.Viewer:     "Order desk",
			auth.Operator:   "Price editor",
			auth.Supervisor: "Price approver",
		},
		Nav: []web.NavItem{
			{Label: "Overview", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Find a price", Path: "/lookup", Role: auth.Viewer},
			{Label: "Prices by date", Path: "/prices", Role: auth.Viewer},
			{Label: "Price lists", Path: "/lists", Role: auth.Viewer},
			{Label: "Compare channels", Path: "/compare", Role: auth.Operator},
			{Label: "Products", Path: "/products", Role: auth.Viewer},
			{Label: "Channels", Path: "/channels", Role: auth.Viewer},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		log.Fatal(err)
	}
	svc := domain.New(app.DB, app.Audit)
	handlers.Register(app, svc)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
