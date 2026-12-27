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
			route.Get("/members", api.ListMembers)
			route.Get("/fields", api.ListFields)

			deals := route.Middleware(tenancy.RequireFeature(models.ModuleDeals))
			deals.Get("/pipelines", api.ListPipelines)
			deals.Get("/deals", api.ListDeals)
			deals.Post("/deals", api.CreateDeal)
			deals.Get("/deals/{deal}", api.ShowDeal)
			deals.Patch("/deals/{deal}", api.UpdateDeal)
			deals.Delete("/deals/{deal}", api.DeleteDeal)
			deals.Post("/deals/{deal}/stage", api.MoveDeal)
			deals.Post("/deals/{deal}/outcome", api.CloseDeal)
			deals.Post("/deals/{record}/messages", api.SendMessage(models.EntityDeal))
			deals.Post("/deals/{record}/restoration", api.Restore(models.EntityDeal))
			deals.Get("/deals/{deal}/products", api.ListDealProducts)
			deals.Post("/deals/{deal}/products", api.CreateDealProduct)
			deals.Patch("/deals/{deal}/products/{line}", api.UpdateDealProduct)
			deals.Delete("/deals/{deal}/products/{line}", api.DeleteDealProduct)

			companies := route.Middleware(tenancy.RequireFeature(models.ModuleCompanies))
			companies.Get("/companies", api.ListCompanies)
			companies.Post("/companies", api.CreateCompany)
			companies.Get("/companies/{company}", api.ShowCompany)
			companies.Patch("/companies/{company}", api.UpdateCompany)
			companies.Delete("/companies/{company}", api.DeleteCompany)
			companies.Post("/companies/{record}/messages", api.SendMessage(models.EntityCompany))
			companies.Post("/companies/{record}/restoration", api.Restore(models.EntityCompany))

			route.Get("/contacts", api.ListContacts)
			route.Post("/contacts", api.CreateContact)
			route.Get("/contacts/{contact}", api.ShowContact)
			route.Patch("/contacts/{contact}", api.UpdateContact)
			route.Delete("/contacts/{contact}", api.DeleteContact)
			route.Post("/contacts/{record}/messages", api.SendMessage(models.EntityContact))
			route.Post("/contacts/{record}/restoration", api.Restore(models.EntityContact))

			records := route.Middleware(tenancy.RequireFeature(models.ModuleRecords))
			records.Get("/record-types", api.ListObjectTypes)
			records.Get("/records", api.ListObjects)
			records.Post("/records", api.CreateObject)
			records.Get("/records/{object}", api.ShowObject)
			records.Patch("/records/{object}", api.UpdateObject)
			records.Delete("/records/{object}", api.DeleteObject)
			records.Post("/records/{record}/restoration", api.Restore(models.EntityObject))

			products := route.Middleware(tenancy.RequireFeature(models.ModuleProducts))
			products.Get("/products", api.ListProducts)
			products.Post("/products", api.CreateProduct)
			products.Get("/products/{product}", api.ShowProduct)
			products.Patch("/products/{product}", api.UpdateProduct)
			products.Delete("/products/{product}", api.DeleteProduct)

			route.Get("/timeline", api.ListActivities)
			route.Post("/timeline", api.CreateActivity)
			route.Get("/timeline/{activity}", api.ShowActivity)
			route.Post("/timeline/{activity}/completion", api.CompleteActivity)
			route.Delete("/timeline/{activity}", api.DeleteActivity)
			route.Patch("/timeline/{activity}", api.UpdateActivity)
			route.Post("/timeline/{record}/restoration", api.Restore(models.EntityActivity))

			quotes := route.Middleware(tenancy.RequireFeature(models.ModuleQuotes))
			quotes.Get("/quotes", api.ListQuotes)
			quotes.Post("/deals/{deal}/quotes", api.CreateQuote)
			quotes.Get("/quotes/{quote}", api.ShowQuote)
			quotes.Patch("/quotes/{quote}", api.UpdateQuote)
			quotes.Delete("/quotes/{quote}", api.DeleteQuote)
			quotes.Post("/quotes/{quote}/lines", api.CreateQuoteLine)
			quotes.Patch("/quotes/{quote}/lines/{line}", api.UpdateQuoteLine)
			quotes.Delete("/quotes/{quote}/lines/{line}", api.DeleteQuoteLine)
			quotes.Post("/quotes/{quote}/sending", api.SendQuote)
			quotes.Post("/quotes/{quote}/revision", api.ReviseQuote)

			route.Get("/messages", api.ListMessages)
			route.Get("/tags", api.ListTags)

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
