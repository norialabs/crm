use laravel::numeric::Decimal;
use serde::Serialize;

pub const MAX_MINOR: i64 = 1_000_000_000_000_000;

const ZERO_DECIMAL_CURRENCIES: &[&str] = &[
    "BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "PYG", "RWF", "UGX", "VND",
];

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Money {
    pub minor: i64,
    pub currency: String,
}

impl Money {
    pub fn new(minor: i64, currency: &str) -> Self {
        Self {
            minor,
            currency: currency.to_owned(),
        }
    }

    pub fn from_decimal(amount: &Decimal, currency: &str) -> Option<Self> {
        let exponent = exponent(currency);

        if amount.fractional_digit_count() > i64::from(exponent) {
            return None;
        }

        let minor = (amount * Decimal::from(10_i64.pow(exponent))).to_i64()?;

        (0..=MAX_MINOR).contains(&minor).then(|| Self::new(minor, currency))
    }
}

pub fn exponent(currency: &str) -> u32 {
    if ZERO_DECIMAL_CURRENCIES.contains(&currency) {
        0
    } else {
        2
    }
}

pub fn bps_from_percent(percent: &Decimal) -> Option<i32> {
    if percent.fractional_digit_count() > 2 {
        return None;
    }

    let bps = (percent * Decimal::from(100_i64)).to_i64()?;

    (0..=10_000).contains(&bps).then_some(bps as i32)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn decimal(text: &str) -> Decimal {
        text.parse().unwrap()
    }

    #[test]
    fn decimals_become_minor_units_in_the_currency_exponent() {
        assert_eq!(
            Money::from_decimal(&decimal("1250.5"), "KES"),
            Some(Money::new(125_050, "KES"))
        );
        assert_eq!(
            Money::from_decimal(&decimal("1250"), "UGX"),
            Some(Money::new(1_250, "UGX"))
        );
        assert_eq!(Money::from_decimal(&decimal("1.005"), "KES"), None);
        assert_eq!(Money::from_decimal(&decimal("12.5"), "UGX"), None);
        assert_eq!(Money::from_decimal(&decimal("-1"), "KES"), None);
    }

    #[test]
    fn percentages_become_basis_points() {
        assert_eq!(bps_from_percent(&decimal("12.5")), Some(1_250));
        assert_eq!(bps_from_percent(&decimal("100")), Some(10_000));
        assert_eq!(bps_from_percent(&decimal("100.01")), None);
        assert_eq!(bps_from_percent(&decimal("0.001")), None);
    }
}
