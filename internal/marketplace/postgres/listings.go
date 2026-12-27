// Package postgres implements the marketplace repositories.
package postgres

import (
	"context"

	"zencial/internal/marketplace"
	"zencial/internal/platform/pg"
)

type Listings struct{ pg.DB } // embedded for IsAdmin

var _ marketplace.ListingRepository = Listings{}

var selectListing = `select l.id, l.title, l.description, l.price_minor, l.currency, l.category, l.condition, l.location, l.status,
	l.created_at, ` + pg.UserCols("u") + `, u.stripe_payouts_enabled, l.parcel_size, coalesce(a.country, '')
	from listings l join users u on u.id = l.seller_id left join addresses a on a.user_id = l.seller_id`

func (r Listings) list(ctx context.Context, sql string, args ...any) ([]marketplace.Listing, error) {
	ls, err := pg.List(ctx, r.DB, func(row pg.Row) (l marketplace.Listing, err error) {
		dest := []any{&l.ID, &l.Title, &l.Description, &l.PriceMinor, &l.Currency, &l.Category, &l.Condition, &l.Location, &l.Status, &l.CreatedAt}
		return l, row.Scan(append(append(dest, pg.UserDest(&l.Seller)...), &l.SellerPayouts, &l.ParcelSize, &l.SellerCountry)...)
	}, sql, args...)
	if err != nil || len(ls) == 0 {
		return ls, err
	}
	ids := make([]string, len(ls))
	for i, l := range ls {
		ids[i] = l.ID
	}
	media, err := pg.Media(ctx, r.DB, "listing_media", "listing_id", ids)
	for i := range ls {
		ls[i].Media = media[ls[i].ID]
	}
	return ls, err
}

const tsq = `(websearch_to_tsquery('danish', $3) || websearch_to_tsquery('english', $3))`

func (r Listings) List(ctx context.Context, q marketplace.ListingQuery) ([]marketplace.Listing, error) {
	return r.list(ctx, selectListing+` where ($1::uuid is null or l.id < $1)
		and ($3 = '' or l.search @@ `+tsq+` or l.title ilike `+pg.Contains("$3")+`)
		and ($4 = '' or l.category = $4)
		and (case when $5 = '' then l.status <> 'sold' else l.seller_id = nullif($5, '')::uuid end)
		and l.price_minor between $6 and $7 and not `+pg.Blocked("l.seller_id", "nullif($9, '')::uuid")+`
		and ($8 = '' or exists (select 1 from listing_communities lc join communities c on c.id = lc.community_id
			where lc.listing_id = l.id and lc.community_id = nullif($8, '')::uuid and
			(c.visibility = 'public' or exists (select 1 from community_members m where m.community_id = c.id and m.user_id = nullif($9, '')::uuid and m.status = 'active'))))
		order by l.id desc limit $2`, q.Before, q.Limit, q.Q, q.Category, q.Seller, q.Min, q.Max, q.Community, q.Viewer)
}

func (r Listings) Search(ctx context.Context, viewer, q string, limit int) ([]marketplace.Listing, error) {
	return r.list(ctx, selectListing+` where l.status <> 'sold' and not `+pg.Blocked("l.seller_id", "$3")+` and (l.search @@ (websearch_to_tsquery('danish', $1) || websearch_to_tsquery('english', $1))
		or l.title ilike `+pg.Contains("$1")+`) order by l.id desc limit $2`, q, limit, viewer)
}

func (r Listings) Get(ctx context.Context, viewer, id string) (marketplace.Listing, error) {
	ls, err := r.list(ctx, selectListing+` where l.id = $1 and not `+pg.Blocked("l.seller_id", "$2"), id, viewer)
	if err != nil || len(ls) == 0 {
		return marketplace.Listing{}, firstErr(err)
	}
	return ls[0], nil
}

func (r Listings) OwnsImages(ctx context.Context, user string, ids []string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select count(distinct id) = cardinality($2::uuid[]) from media
		where id = any($2::uuid[]) and owner_id = $1 and kind = 'image'`, user, ids).Scan(&ok)
	return
}

// setMedia replaces a listing's images, in order.
func setMedia(ctx context.Context, tx pg.DB, listingID string, ids []string) error {
	if _, err := tx.Exec(ctx, `delete from listing_media where listing_id = $1`, listingID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `insert into listing_media (listing_id, media_id, position)
		select $1, t.m, t.o from unnest($2::uuid[]) with ordinality as t(m, o)`, listingID, ids)
	return err
}

func (r Listings) Create(ctx context.Context, seller string, f marketplace.ListingFields) (id string, err error) {
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		if err := tx.QueryRow(ctx, `insert into listings (seller_id, title, description, price_minor, currency, category, condition, location, parcel_size)
			values ($1, $2, coalesce($3, ''), $4, coalesce($5, 'DKK'), coalesce($6, 'other'), coalesce($7, 'used'), coalesce($8, ''), coalesce($9, ''))
			returning id`, seller, f.Title, f.Description, f.PriceMinor, f.Currency, f.Category, f.Condition, f.Location, f.ParcelSize).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `insert into listing_communities (listing_id, community_id)
			select $1, c from unnest($2::uuid[]) c on conflict do nothing`, id, f.CommunityIDs); err != nil {
			return err
		}
		// One post per group puts the listing in its members' feeds; the embed carries the content.
		if _, err := tx.Exec(ctx, `insert into posts (author_id, target_type, target_id, listing_id)
			select $1, 'community', community_id, listing_id from listing_communities where listing_id = $2`, seller, id); err != nil {
			return err
		}
		return setMedia(ctx, tx, id, f.MediaIDs)
	})
	return
}

func (r Listings) Update(ctx context.Context, id string, f marketplace.ListingFields) error {
	return r.DB.Tx(ctx, func(tx pg.DB) error {
		if _, err := tx.Exec(ctx, `update listings set title = coalesce($2, title), description = coalesce($3, description),
			price_minor = coalesce($4, price_minor), currency = coalesce($5, currency), category = coalesce($6, category),
			condition = coalesce($7, condition), location = coalesce($8, location), status = coalesce($9, status),
			parcel_size = coalesce($10, parcel_size)
			where id = $1`, id, f.Title, f.Description, f.PriceMinor, f.Currency, f.Category, f.Condition, f.Location, f.Status, f.ParcelSize); err != nil {
			return err
		}
		if f.MediaIDs != nil {
			return setMedia(ctx, tx, id, f.MediaIDs)
		}
		return nil
	})
}

func (r Listings) SellerID(ctx context.Context, id string) (seller string, err error) {
	err = r.DB.QueryRow(ctx, `select seller_id from listings where id = $1`, id).Scan(&seller)
	return
}

func (r Listings) HasOpenOrder(ctx context.Context, id string) (open bool, err error) {
	err = r.DB.QueryRow(ctx, `select exists (select 1 from order_state where listing_id = $1 and status in ('pending', 'paid', 'shipped'))`, id).Scan(&open)
	return
}

func (r Listings) Communities(ctx context.Context, viewer, id string) ([]marketplace.CommunityRef, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (c marketplace.CommunityRef, err error) { return c, row.Scan(&c.ID, &c.Slug, &c.Name) },
		`select c.id, c.slug, c.name from listing_communities lc join communities c on c.id = lc.community_id
		where lc.listing_id = $2 and (c.visibility = 'public'
			or exists (select 1 from community_members m where m.community_id = c.id and m.user_id = $1 and m.status = 'active'))
		order by c.name`, viewer, id)
}

func (r Listings) MemberOfAll(ctx context.Context, user string, communityIDs []string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select count(*) = cardinality(array(select distinct unnest($2::uuid[]))) from community_members
		where community_id = any($2::uuid[]) and user_id = $1 and status = 'active'`, user, communityIDs).Scan(&ok)
	return
}

func (r Listings) Delete(ctx context.Context, id string) error {
	return r.DB.Tx(ctx, func(tx pg.DB) error {
		if _, err := tx.Exec(ctx, `update posts set deleted_at = now() where listing_id = $1 and deleted_at is null`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `delete from listings where id = $1`, id)
		return err
	})
}

func addressDest(a *marketplace.Address) []any {
	return []any{&a.Name, &a.Line1, &a.Line2, &a.PostalCode, &a.City, &a.Country, &a.Phone}
}

func (r Listings) Address(ctx context.Context, user string) (a marketplace.Address, err error) {
	err = r.DB.QueryRow(ctx, `select name, line1, line2, postal_code, city, country, phone from addresses where user_id = $1`, user).Scan(addressDest(&a)...)
	return
}

func (r Listings) SaveAddress(ctx context.Context, user string, a marketplace.Address) error {
	_, err := r.DB.Exec(ctx, `insert into addresses (user_id, name, line1, line2, postal_code, city, country, phone)
		values ($1, $2, $3, $4, $5, $6, $7, $8)
		on conflict (user_id) do update set name = excluded.name, line1 = excluded.line1, line2 = excluded.line2,
			postal_code = excluded.postal_code, city = excluded.city, country = excluded.country, phone = excluded.phone, updated_at = now()`,
		user, a.Name, a.Line1, a.Line2, a.PostalCode, a.City, a.Country, a.Phone)
	return err
}

func (r Listings) DeleteAddress(ctx context.Context, user string) error {
	_, err := r.DB.Exec(ctx, `delete from addresses where user_id = $1`, user)
	return err
}
