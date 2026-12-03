package routes

import (
	"go.laravel.com/config"
	"go.laravel.com/routing"

	"app/events"
	"app/handlers/api"
	"app/models"
)

func API(route *routing.Router, cfg *config.Config) {
	route.Prefix("/v1").
		Middleware(api.Authenticate(events.SourceAPI, models.AbilityRead, models.AbilityWrite)).
		Group(func(route *routing.Router) {
			route.Get("/me", api.Me)
			route.Get("/search", api.Search)
			route.Get("/pipelines", api.ListPipelines)
			route.Get("/members", api.ListMembers)
			route.Get("/fields", api.ListFields)

			route.Get("/deals", api.ListDeals)
			route.Post("/deals", api.CreateDeal)
			route.Get("/deals/{deal}", api.ShowDeal)
			route.Patch("/deals/{deal}", api.UpdateDeal)
			route.Delete("/deals/{deal}", api.DeleteDeal)
			route.Post("/deals/{deal}/stage", api.MoveDeal)
			route.Post("/deals/{deal}/outcome", api.CloseDeal)

			route.Get("/organizations", api.ListOrganizations)
			route.Post("/organizations", api.CreateOrganization)
			route.Get("/organizations/{organization}", api.ShowOrganization)
			route.Patch("/organizations/{organization}", api.UpdateOrganization)
			route.Delete("/organizations/{organization}", api.DeleteOrganization)

			route.Get("/contacts", api.ListContacts)
			route.Post("/contacts", api.CreateContact)
			route.Get("/contacts/{contact}", api.ShowContact)
			route.Patch("/contacts/{contact}", api.UpdateContact)
			route.Delete("/contacts/{contact}", api.DeleteContact)

			route.Get("/partners", api.ListPartners)
			route.Post("/partners", api.CreatePartner)
			route.Get("/partners/{partner}", api.ShowPartner)
			route.Patch("/partners/{partner}", api.UpdatePartner)
			route.Delete("/partners/{partner}", api.DeletePartner)

			route.Get("/products", api.ListProducts)
			route.Post("/products", api.CreateProduct)
			route.Get("/products/{product}", api.ShowProduct)
			route.Patch("/products/{product}", api.UpdateProduct)

			route.Get("/activities", api.ListActivities)
			route.Post("/activities", api.CreateActivity)
			route.Get("/activities/{activity}", api.ShowActivity)
			route.Post("/activities/{activity}/completion", api.CompleteActivity)
			route.Delete("/activities/{activity}", api.DeleteActivity)
		})
}
