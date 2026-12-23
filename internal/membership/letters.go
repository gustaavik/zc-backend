package membership

import (
	"fmt"
	"time"
)

type letter struct{ subject, body string }

// welcome confirms the purchase in writing, which the law requires, including how to regret and cancel it.
func (s *Service) welcome(m Member) letter {
	kr := Prices[m.Subscription.Interval] / 100
	if m.Locale == "en" {
		per := map[string]string{"month": "month", "year": "year"}[m.Subscription.Interval]
		return letter{"Zencial: thank you for your support", fmt.Sprintf(`Thank you for becoming a Zencial supporter!

Your membership costs DKK %d a %s including VAT and renews automatically until you cancel it.

Cancel: any time at %s. It then runs until the end of the period you've paid for.
Regret: you can withdraw within 14 days without giving a reason and get all your money back. Use the button on the
same page, or write to %s.

Terms: %s/terms
`, kr, per, s.page(), s.Contact, s.BaseURL)}
	}
	per := map[string]string{"month": "md.", "year": "år"}[m.Subscription.Interval]
	return letter{"Zencial: tak for din støtte", fmt.Sprintf(`Tak, fordi du er blevet støttemedlem af Zencial!

Medlemskabet koster %d kr. pr. %s inkl. moms og fornyes automatisk, til du opsiger det.

Opsig: når som helst på %s. Det løber så til slutningen af den periode, du har betalt for.
Fortryd: du kan fortryde inden for 14 dage uden at give en grund og få alle pengene tilbage. Brug knappen på samme
side, eller skriv til %s.

Vilkår: %s/terms
`, kr, per, s.page(), s.Contact, s.BaseURL)}
}

// withdrawn is the receipt, with date and time, that the law requires for an online withdrawal.
func (s *Service) withdrawn(m Member, at time.Time) letter {
	when := at.UTC().Format("2006-01-02 15:04 UTC")
	if m.Locale == "en" {
		return letter{"Zencial: you have withdrawn from your membership", fmt.Sprintf(`We received your withdrawal from the Zencial supporter membership on %s.

The membership has ended and the full amount is on its way back to your card, usually within 5-10 working days.
Questions? Write to %s.
`, when, s.Contact)}
	}
	return letter{"Zencial: du har fortrudt dit medlemskab", fmt.Sprintf(`Vi modtog din fortrydelse af støttemedlemskabet på Zencial %s.

Medlemskabet er stoppet, og hele beløbet er på vej tilbage til dit kort, normalt inden for 5-10 hverdage.
Spørgsmål? Skriv til %s.
`, when, s.Contact)}
}
