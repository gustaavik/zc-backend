package marketplace

import (
	"context"
	"errors"
	"strings"

	"zencial/internal/core"
)

type ListingService struct{ Repo ListingRepository }

const maxImages = 10

func (s *ListingService) List(ctx context.Context, q ListingQuery) ([]Listing, error) {
	if q.Max == 0 {
		q.Max = 1 << 62
	}
	return s.Repo.List(ctx, q)
}

func (s *ListingService) Get(ctx context.Context, viewer, id string) (Listing, error) {
	l, err := s.Repo.Get(ctx, viewer, id)
	if err != nil {
		return l, err
	}
	l.Communities, err = s.Repo.Communities(ctx, viewer, id)
	return l, err
}

func (s *ListingService) checkMedia(ctx context.Context, user string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	ok, err := s.Repo.OwnsImages(ctx, user, ids)
	if err != nil {
		return err
	}
	if !ok {
		return core.Invalid("media_invalid")
	}
	return nil
}

// checkShipping: an item can only be shipped from a saved address, which has to be in Scandinavia.
func (s *ListingService) checkShipping(ctx context.Context, seller string, f ListingFields) error {
	if f.ParcelSize == nil || *f.ParcelSize == "" {
		return nil
	}
	_, err := s.Repo.Address(ctx, seller)
	if errors.Is(err, core.ErrNotFound) {
		return core.Invalid("address_required")
	}
	return err
}

func (s *ListingService) Address(ctx context.Context, user string) (Address, error) {
	return s.Repo.Address(ctx, user)
}

func (s *ListingService) SaveAddress(ctx context.Context, user string, a Address) (Address, error) {
	a, err := a.clean()
	if err != nil {
		return a, err
	}
	return a, s.Repo.SaveAddress(ctx, user, a)
}

func (s *ListingService) DeleteAddress(ctx context.Context, user string) error {
	return s.Repo.DeleteAddress(ctx, user)
}

func (s *ListingService) Create(ctx context.Context, seller string, f ListingFields) (Listing, error) {
	if f.Title == nil || strings.TrimSpace(*f.Title) == "" || f.PriceMinor == nil || !validCategory(f.Category) || !validParcelSize(f.ParcelSize) || len(f.MediaIDs) > maxImages {
		return Listing{}, core.Invalid("listing_invalid")
	}
	if err := s.checkShipping(ctx, seller, f); err != nil {
		return Listing{}, err
	}
	title := strings.TrimSpace(*f.Title)
	f.Title = &title
	if err := s.checkMedia(ctx, seller, f.MediaIDs); err != nil {
		return Listing{}, err
	}
	if len(f.CommunityIDs) > 0 {
		ok, err := s.Repo.MemberOfAll(ctx, seller, f.CommunityIDs)
		if err != nil {
			return Listing{}, err
		}
		if !ok {
			return Listing{}, core.ErrForbidden
		}
	}
	id, err := s.Repo.Create(ctx, seller, f)
	if err != nil {
		return Listing{}, err
	}
	return s.Get(ctx, seller, id)
}

// Update is for the seller only.
func (s *ListingService) Update(ctx context.Context, user, id string, f ListingFields) (Listing, error) {
	if !validCategory(f.Category) || !validParcelSize(f.ParcelSize) || len(f.MediaIDs) > maxImages {
		return Listing{}, core.Invalid("listing_invalid")
	}
	f.CommunityIDs = nil // groups are chosen on create only
	seller, err := s.Repo.SellerID(ctx, id)
	if err != nil {
		return Listing{}, err
	}
	if seller != user {
		return Listing{}, core.ErrForbidden
	}
	if err := s.checkShipping(ctx, user, f); err != nil {
		return Listing{}, err
	}
	if err := s.checkMedia(ctx, user, f.MediaIDs); err != nil {
		return Listing{}, err
	}
	if err := s.Repo.Update(ctx, id, f); err != nil {
		return Listing{}, err
	}
	return s.Get(ctx, user, id)
}

// Delete is for the seller and admins, and not while someone is buying it.
func (s *ListingService) Delete(ctx context.Context, user, id string) error {
	seller, err := s.Repo.SellerID(ctx, id)
	if err != nil {
		return err
	}
	if seller != user {
		admin, err := s.Repo.IsAdmin(ctx, user)
		if err != nil {
			return err
		}
		if !admin {
			return core.ErrForbidden
		}
	}
	open, err := s.Repo.HasOpenOrder(ctx, id)
	if err != nil {
		return err
	}
	if open {
		return core.Conflict("orders_open")
	}
	return s.Repo.Delete(ctx, id)
}
