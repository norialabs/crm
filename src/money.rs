use std::collections::BTreeMap;

use laravel::numeric::Decimal;
use serde::Serialize;

pub const MAX_MINOR: i64 = 1_000_000_000_000_000;

const SYMBOLS: &[(&str, &str)] = &[("EUR", "\u{20ac}"), ("KES", "Ksh"), ("USD", "$")];

const CENT_CURRENCIES: &[&str] = &["EUR", "USD"];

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

        if amount < &Decimal::from(0) {
            return None;
        }
        let scaled = amount * Decimal::from(10_i64.pow(exponent));
        let half = Decimal::from(5) / Decimal::from(10);
        let minor = (scaled + half).to_i64()?;

        (0..=MAX_MINOR).contains(&minor).then(|| Self::new(minor, currency))
    }
}

#[derive(Clone, Debug, Serialize)]
pub struct Currency {
    pub symbol: &'static str,
    pub exponent: u32,
}

pub fn currencies() -> BTreeMap<&'static str, Currency> {
    SYMBOLS
        .iter()
        .map(|&(code, symbol)| {
            (
                code,
                Currency {
                    symbol,
                    exponent: exponent(code),
                },
            )
        })
        .collect()
}

pub fn codes() -> Vec<&'static str> {
    SYMBOLS.iter().map(|(code, _)| *code).collect()
}

pub fn is_offered(currency: &str) -> bool {
    SYMBOLS.iter().any(|(code, _)| *code == currency)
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

pub fn major(minor: i64, currency: &str) -> String {
    let exponent = exponent(currency) as usize;
    let mut digits = minor.unsigned_abs().to_string();
    while digits.len() <= exponent {
        digits.insert(0, '0');
    }
    if exponent > 0 {
        digits.insert(digits.len() - exponent, '.');
    }
    if minor < 0 {
        digits.insert(0, '-');
    }
    digits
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
    if CENT_CURRENCIES.contains(&currency) { 2 } else { 0 }
}

pub fn bps_from_percent(percent: &Decimal) -> Option<i32> {
    if percent.fractional_digit_count() > 2 {
        return None;
    }

    let bps = (percent * Decimal::from(100_i64)).to_i64()?;

    (0..=10_000).contains(&bps).then_some(bps as i32)
}

pub fn divide_rounded(numerator: i128, denominator: i128) -> i128 {
    let quotient = numerator / denominator;
    let remainder = numerator % denominator;
    if remainder.abs() * 2 >= denominator.abs() {
        quotient + numerator.signum() * denominator.signum()
    } else {
        quotient
    }
}

pub fn share(minor: i64, bps: i32) -> i64 {
    saturate(divide_rounded(i128::from(minor) * i128::from(bps), 10_000))
}

pub fn saturate(value: i128) -> i64 {
    i64::try_from(value).unwrap_or(if value < 0 { i64::MIN } else { i64::MAX })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn decimal(text: &str) -> Decimal {
        text.parse().unwrap()
    }

    #[test]
    fn decimals_round_to_the_nearest_minor_unit_of_the_currency() {
        let cases = [
            ("1250", "KES", Some(1_250)),
            ("1250.50", "KES", Some(1_251)),
            ("1250.49", "KES", Some(1_250)),
            ("2500.00", "KES", Some(2_500)),
            ("10.555", "EUR", Some(1_056)),
            ("19.99", "USD", Some(1_999)),
            ("1.005", "USD", Some(101)),
            ("-1", "KES", None),
        ];
        for (amount, currency, minor) in cases {
            assert_eq!(
                Money::from_decimal(&decimal(amount), currency),
                minor.map(|minor| Money::new(minor, currency)),
                "{amount} {currency}"
            );
        }
    }

    #[test]
    fn amounts_display_grouped_with_cents_only_when_present() {
        assert_eq!(display(54_000, "KES"), "Ksh 54,000");
        assert_eq!(display(125_050, "USD"), "$1,250.50");
        assert_eq!(display(5, "EUR"), "\u{20ac}0.05");
        assert_eq!(display(-199_900, "USD"), "-$1,999");
        assert_eq!(display_bps(1_250), "12.5%");
        assert_eq!(display_bps(1_862), "18.62%");
        assert_eq!(display_bps(1_000), "10%");
    }

    #[test]
    fn percentages_become_basis_points() {
        assert_eq!(bps_from_percent(&decimal("12.5")), Some(1_250));
        assert_eq!(bps_from_percent(&decimal("100")), Some(10_000));
        assert_eq!(share(1_004, 1_250), 126);
        assert_eq!(share(1_003, 1_250), 125);
        assert_eq!(divide_rounded(-15, 10), -2);
        assert_eq!(bps_from_percent(&decimal("100.01")), None);
        assert_eq!(bps_from_percent(&decimal("0.001")), None);
    }
}
