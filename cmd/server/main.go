// server は analytics を起動する。
package main

import (
	"net/http"

	"connectrpc.com/connect"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1/analyticsv1connect"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-analytics/db"
	"github.com/tsutsumi389/nakamise-analytics/internal/experiment"
	"github.com/tsutsumi389/nakamise-analytics/internal/report"
)

func main() {
	app.Main("analytics", db.Migrations(), setup)
}

// setup はAPIとイベントの処理を組み立てる。
func setup(a *app.App) error {
	a.Server.Handle(func(opts ...connect.HandlerOption) (string, http.Handler) {
		return analyticsv1connect.NewAnalyticsServiceHandler(&report.Handler{DB: a.DB}, opts...)
	})
	a.Server.Handle(func(opts ...connect.HandlerOption) (string, http.Handler) {
		return analyticsv1connect.NewExperimentServiceHandler(&experiment.Handler{DB: a.DB}, opts...)
	})
	sub := event.NewSubscriber(a.Name, a.DB, a.JS, a.Log)
	report.Subscribe(sub)
	a.Go(sub.Run)
	products := event.NewSubscriber(a.Name+"-products", a.DB, a.JS, a.Log)
	report.SubscribeProducts(products)
	a.Go(products.Run)
	images := event.NewSubscriber(a.Name+"-image-tests", a.DB, a.JS, a.Log)
	experiment.SubscribeImageTests(images)
	a.Go(images.Run)
	return nil
}
