use laravel::numeric::Decimal;
use serde::Serialize;

pub const MAX_MINOR: i64 = 1_000_000_000_000_000;

const ZERO_DECIMAL_CURRENCIES: &[&str] = &[
    "BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "PYG", "RWF", "UGX", "VND",
];

const SYMBOLS: &[(&str, &str)] = &[
    ("KES", "Ksh"),
    ("UGX", "USh"),
    ("TZS", "TSh"),
    ("RWF", "FRw"),
    ("BIF", "FBu"),
    ("ETB", "Br"),
    ("NGN", "\u{20a6}"),
    ("GHS", "GH\u{20b5}"),
    ("ZAR", "R"),
    ("EGP", "E\u{a3}"),
    ("USD", "$"),
    ("EUR", "\u{20ac}"),
    ("GBP", "\u{a3}"),
    ("INR", "\u{20b9}"),
    ("CNY", "CN\u{a5}"),
    ("JPY", "\u{a5}"),
    ("CAD", "CA$"),
    ("AUD", "A$"),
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

pub fn display(minor: i64, currency: &str) -> String {
    let exponent = exponent(currency);
    let unit = 10_i64.pow(exponent);
    let (whole, fraction) = (minor.abs() / unit, minor.abs() % unit);

    let digits = whole.to_string();
    let mut grouped = String::new();
    for (index, digit) in digits.chars().enumerate() {
        if index > 0 && (digits.len() - index) % 3 == 0 {
            grouped.push(',');
        }
        grouped.push(digit);
    }

    let amount = if fraction == 0 {
        grouped
    } else {
        format!("{grouped}.{fraction:0width$}", width = exponent as usize)
    };

    with_symbol(currency, minor < 0, &amount)
}

pub fn symbol(currency: &str) -> &str {
    SYMBOLS
        .iter()
        .find(|(code, _)| *code == currency)
        .map_or(currency, |(_, symbol)| symbol)
}

fn with_symbol(currency: &str, negative: bool, amount: &str) -> String {
    let symbol = symbol(currency);
    let sign = if negative { "-" } else { "" };
    let gap = if symbol.ends_with(|c: char| c.is_ascii_alphabetic()) {
        " "
    } else {
        ""
    };

    format!("{sign}{symbol}{gap}{amount}")
}

pub fn display_bps(bps: i32) -> String {
    let whole = bps / 100;
    let fraction = bps % 100;

    match fraction {
        0 => format!("{whole}%"),
        f if f % 10 == 0 => format!("{whole}.{}%", f / 10),
        f => format!("{whole}.{f:02}%"),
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
    fn amounts_display_grouped_with_cents_only_when_present() {
        assert_eq!(display(5_400_000, "KES"), "Ksh 54,000");
        assert_eq!(display(125_050, "KES"), "Ksh 1,250.50");
        assert_eq!(display(1_250, "UGX"), "USh 1,250");
        assert_eq!(display(5, "KES"), "Ksh 0.05");
        assert_eq!(display(-199_900, "USD"), "-$1,999");
        assert_eq!(display(1_000, "XOF"), "XOF 10");
        assert_eq!(display_bps(1_250), "12.5%");
        assert_eq!(display_bps(1_862), "18.62%");
        assert_eq!(display_bps(1_000), "10%");
    }

    #[test]
    fn percentages_become_basis_points() {
        assert_eq!(bps_from_percent(&decimal("12.5")), Some(1_250));
        assert_eq!(bps_from_percent(&decimal("100")), Some(10_000));
        assert_eq!(bps_from_percent(&decimal("100.01")), None);
        assert_eq!(bps_from_percent(&decimal("0.001")), None);
    }
}
