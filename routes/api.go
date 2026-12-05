package routes

import (
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/events"
	"app/handlers/api"
	"app/models"
	"app/tenancy"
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

			route.Get("/companies", api.ListCompanies)
			route.Post("/companies", api.CreateCompany)
			route.Get("/companies/{company}", api.ShowCompany)
			route.Patch("/companies/{company}", api.UpdateCompany)
			route.Delete("/companies/{company}", api.DeleteCompany)

			route.Get("/contacts", api.ListContacts)
			route.Post("/contacts", api.CreateContact)
			route.Get("/contacts/{contact}", api.ShowContact)
			route.Patch("/contacts/{contact}", api.UpdateContact)
			route.Delete("/contacts/{contact}", api.DeleteContact)

			route.Get("/object-types", api.ListObjectTypes)
			route.Get("/objects", api.ListObjects)
			route.Post("/objects", api.CreateObject)
			route.Get("/objects/{object}", api.ShowObject)
			route.Patch("/objects/{object}", api.UpdateObject)
			route.Delete("/objects/{object}", api.DeleteObject)
			route.Post("/objects/{record}/restoration", api.Restore(models.EntityObject))

			route.Get("/products", api.ListProducts)
			route.Post("/products", api.CreateProduct)
			route.Get("/products/{product}", api.ShowProduct)
			route.Patch("/products/{product}", api.UpdateProduct)

			route.Get("/activities", api.ListActivities)
			route.Post("/activities", api.CreateActivity)
			route.Get("/activities/{activity}", api.ShowActivity)
			route.Post("/activities/{activity}/completion", api.CompleteActivity)
			route.Delete("/activities/{activity}", api.DeleteActivity)
			route.Patch("/activities/{activity}", api.UpdateActivity)
			route.Delete("/products/{product}", api.DeleteProduct)
			route.Get("/deals/{deal}/products", api.ListDealProducts)
			route.Post("/deals/{deal}/products", api.CreateDealProduct)
			route.Patch("/deals/{deal}/products/{line}", api.UpdateDealProduct)
			route.Delete("/deals/{deal}/products/{line}", api.DeleteDealProduct)
			route.Get("/quotes", api.ListQuotes)
			route.Post("/deals/{deal}/quotes", api.CreateQuote)
			route.Get("/quotes/{quote}", api.ShowQuote)
			route.Patch("/quotes/{quote}", api.UpdateQuote)
			route.Delete("/quotes/{quote}", api.DeleteQuote)
			route.Post("/quotes/{quote}/lines", api.CreateQuoteLine)
			route.Patch("/quotes/{quote}/lines/{line}", api.UpdateQuoteLine)
			route.Delete("/quotes/{quote}/lines/{line}", api.DeleteQuoteLine)
			route.Post("/quotes/{quote}/sending", api.SendQuote)
			route.Post("/quotes/{quote}/revision", api.ReviseQuote)
			route.Get("/messages", api.ListMessages)
			route.Get("/tags", api.ListTags)
			for path, entity := range map[string]models.Entity{
				"deals": models.EntityDeal, "companies": models.EntityCompany, "contacts": models.EntityContact,
			} {
				route.Post("/"+path+"/{record}/messages", api.SendMessage(entity))
				route.Post("/"+path+"/{record}/restoration", api.Restore(entity))
			}
			route.Post("/activities/{record}/restoration", api.Restore(models.EntityActivity))

			route.Middleware(web.MiddlewareFunc(tenancy.RequirePartners)).Group(func(route *routing.Router) {
				route.Get("/partners", api.ListPartners)
				route.Post("/partners", api.CreatePartner)
				route.Get("/partners/{partner}", api.ShowPartner)
				route.Patch("/partners/{partner}", api.UpdatePartner)
				route.Delete("/partners/{partner}", api.DeletePartner)
				route.Post("/partners/{record}/messages", api.SendMessage(models.EntityPartner))
				route.Post("/partners/{record}/restoration", api.Restore(models.EntityPartner))
				route.Get("/commissions", api.ListCommissions)
				route.Patch("/commissions/{commission}", api.UpdateCommission)
			})
		})
}
