//! Validation of the configurable global-shortcut string.
//!
//! The string lives in `config.json` (hand-editable) and is handed to the
//! global-shortcut plugin. Core only decides whether the string *looks like* a
//! sane accelerator; the authoritative parse happens in the plugin, which
//! still fails closed on anything we let through here.

use crate::AppError;

pub const DEFAULT_SHORTCUT: &str = "CommandOrControl+Shift+Space";

const MODIFIERS: &[&str] = &[
    "commandorcontrol",
    "cmdorctrl",
    "control",
    "ctrl",
    "command",
    "cmd",
    "super",
    "meta",
    "alt",
    "option",
    "shift",
];

/// Single-character keys (parsed case-insensitively) and named keys.
const NAMED_KEYS: &[&str] = &[
    "space",
    "tab",
    "enter",
    "return",
    "backspace",
    "delete",
    "escape",
    "esc",
    "minus",
    "equal",
    "comma",
    "period",
    "slash",
    "backquote",
    "backslash",
    "semicolon",
    "quote",
    "arrowup",
    "arrowdown",
    "arrowleft",
    "arrowright",
    "up",
    "down",
    "left",
    "right",
    "insert",
    "home",
    "end",
    "pageup",
    "pagedown",
];

const MAX_LEN: usize = 48;

/// Validate a user-provided accelerator string such as
/// `CommandOrControl+Shift+Space` or `Ctrl+Alt+K`.
///
/// Structure: 1-4 `+`-separated tokens, at most one non-modifier key last.
/// Modifiers are case-insensitive. Exactly one main key is required.
pub fn validate_shortcut(input: &str) -> Result<(), AppError> {
    let trimmed = input.trim();
    if trimmed.is_empty() || trimmed.len() > MAX_LEN {
        return Err(AppError::invalid("shortcut is empty or too long"));
    }
    if !trimmed
        .chars()
        .all(|c| c.is_ascii_alphanumeric() || matches!(c, '+' | ' ' | '-'))
    {
        return Err(AppError::invalid(
            "shortcut contains unsupported characters",
        ));
    }
    let tokens: Vec<String> = trimmed
        .split('+')
        .map(|t| t.trim().to_ascii_lowercase())
        .collect();
    if tokens.len() < 2 || tokens.len() > 4 {
        return Err(AppError::invalid(
            "shortcut needs at least one modifier and one key",
        ));
    }
    let Some((keys, mods)) = tokens.split_last() else {
        return Err(AppError::invalid("shortcut is empty"));
    };
    if !is_key(keys) {
        return Err(AppError::invalid("shortcut must end with a key"));
    }
    let mut seen = std::collections::BTreeSet::new();
    for m in mods {
        if !MODIFIERS.contains(&m.as_str()) || !seen.insert(m.as_str()) {
            return Err(AppError::invalid("shortcut has an unknown modifier"));
        }
    }
    Ok(())
}

fn is_key(token: &str) -> bool {
    if NAMED_KEYS.contains(&token) {
        return true;
    }
    // Single ASCII letter or digit ("k", "5").
    token.len() == 1 && token.chars().next().is_some_and(|c| c.is_ascii_alphanumeric())
    // F-keys and other function keys: F1..F24.
    || {
        token.len() >= 2
            && token.starts_with('f')
            && token[1..].parse::<u8>().is_ok_and(|n| (1..=24).contains(&n))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn accepts_sane_accelerators() {
        for ok in [
            DEFAULT_SHORTCUT,
            "Ctrl+Alt+K",
            "CmdOrCtrl+N",
            "CommandOrControl+Shift+O",
            "Alt+F2",
            "Ctrl+Shift+ArrowUp",
            "super+period",
            "Ctrl+Shift+5",
        ] {
            assert!(validate_shortcut(ok).is_ok(), "should accept {ok}");
        }
        // Whitespace around tokens is trimmed.
        assert!(validate_shortcut("Ctrl + Shift + P").is_ok());
    }

    #[test]
    fn rejects_hostile_or_garbage() {
        for bad in [
            "",
            "   ",
            "K",                                 // no modifier
            "Ctrl",                              // no key
            "Ctrl+K+Alt",                        // key not last
            "Ctrl+Alt+K+Shift+P",                // too many tokens
            "Ctrl++K",                           // empty token
            "Ctrl+Shift+",                       // trailing empty token
            "Ctrl+../../etc",                    // path smuggling
            "Ctrl+Sh\u{00ed}ft",                 // non-ASCII
            "Ctrl;rm -rf /",                     // shell-ish
            "Ctrl+Shift+Space+;",                // bad char
            &format!("Ctrl+{}", "a".repeat(60)), // too long
            "Ctrl+Ctrl+K",                       // duplicate modifier
            "Hyper+K",                           // unsupported modifier
            "Ctrl+F99",                          // out-of-range F-key
        ] {
            assert!(validate_shortcut(bad).is_err(), "should reject {bad:?}");
        }
    }

    #[test]
    fn case_and_alias_insensitive() {
        assert!(validate_shortcut("commandorcontrol+SHIFT+SPACE").is_ok());
        assert!(validate_shortcut("cmdorctrl+Shift+Space").is_ok());
        assert!(validate_shortcut("option+Minus").is_ok());
    }
}
