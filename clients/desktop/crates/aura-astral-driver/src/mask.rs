use std::io::Cursor;

use image::codecs::jpeg::JpegEncoder;
use image::codecs::png::PngEncoder;
use image::{ColorType, ImageEncoder};

use crate::error::AstralError;
use crate::model::{
    AccessibilityNode, AccessibilitySnapshot, CaptureFormat, RawBgraFrame, RectI32,
    DEFAULT_JPEG_QUALITY,
};

const BUILTIN_SENSITIVE_APP_TOKENS: &[&str] = &[
    "1password",
    "com.1password",
    "bitwarden",
    "com.bitwarden",
    "keepassxc",
    "org.keepassxc",
    "keepass",
    "keychainaccess",
    "keychain access",
    "com.apple.keychainaccess",
    "com.apple.passwords",
    "apple passwords",
    "credentialmanager",
    "credential manager",
    "gnome-keyring",
    "seahorse",
    "kwallet",
    "lastpass",
    "dashlane",
    "enpass",
    "nordpass",
    "protonpass",
];

const BUILTIN_SENSITIVE_TITLE_TOKENS: &[&str] = &[
    "incognito",
    "inprivate",
    "private browsing",
    "private window",
    "credential manager",
    "keychain access",
    "1password",
    "bitwarden",
    "keepassxc",
];

#[must_use]
pub fn is_builtin_sensitive_app(app_id: &str, window_title: &str) -> bool {
    let app_lower = app_id.trim().to_ascii_lowercase();
    if !app_lower.is_empty()
        && (app_lower == "passwords"
            || BUILTIN_SENSITIVE_APP_TOKENS
                .iter()
                .any(|token| app_lower.contains(token)))
    {
        return true;
    }
    let title_lower = window_title.trim().to_ascii_lowercase();
    !title_lower.is_empty()
        && BUILTIN_SENSITIVE_TITLE_TOKENS
            .iter()
            .any(|token| title_lower.contains(token))
}

#[must_use]
pub fn matches_app_list(app_id: &str, list: &[String]) -> bool {
    let candidate = app_id.trim();
    if candidate.is_empty() {
        return false;
    }
    list.iter()
        .any(|entry| entry.trim().eq_ignore_ascii_case(candidate))
}

#[derive(Debug, Clone)]
pub struct PrivacyShield {
    allowed_apps: Vec<String>,
    sensitive_apps: Vec<String>,
    builtin_denylist_enabled: bool,
    mask_padding_px: u32,
}

impl PrivacyShield {
    #[must_use]
    pub fn new(
        allowed_apps: Vec<String>,
        sensitive_apps: Vec<String>,
        builtin_denylist_enabled: bool,
        mask_padding_px: u32,
    ) -> Self {
        Self {
            allowed_apps,
            sensitive_apps,
            builtin_denylist_enabled,
            mask_padding_px,
        }
    }

    #[must_use]
    pub fn is_app_sensitive(&self, app_id: &str, window_title: &str) -> bool {
        if matches_app_list(app_id, &self.sensitive_apps) {
            return true;
        }
        self.builtin_denylist_enabled && is_builtin_sensitive_app(app_id, window_title)
    }

    pub fn collect_snapshot_mask_rects(
        &self,
        snap: &AccessibilitySnapshot,
        logical_width: u32,
        logical_height: u32,
    ) -> Result<Vec<RectI32>, AstralError> {
        if logical_width == 0 || logical_height == 0 {
            return Err(AstralError::privacy_mask_failed(
                "logical display dimensions must be positive for privacy shielding",
            ));
        }
        let focused = snap.focused_app.trim();
        if focused.is_empty() && snap.elements.is_empty() {
            return Err(AstralError::privacy_mask_failed(
                "accessibility snapshot has neither focused app nor window geometry",
            ));
        }
        let mut rects = collect_mask_rects(
            &snap.elements,
            &self.allowed_apps,
            &self.sensitive_apps,
            self.builtin_denylist_enabled,
            self.mask_padding_px,
        );
        let focused_title = snap
            .elements
            .iter()
            .find(|el| !snap.focused_ref.is_empty() && el.ref_id == snap.focused_ref)
            .or_else(|| {
                snap.elements.iter().find(|el| {
                    !focused.is_empty()
                        && el.app_id.trim().eq_ignore_ascii_case(focused)
                        && !el.window_title.trim().is_empty()
                })
            })
            .map_or("", |el| el.window_title.as_str());
        let focused_blocked = focused.is_empty()
            || !matches_app_list(focused, &self.allowed_apps)
            || self.is_app_sensitive(focused, focused_title);
        if focused_blocked {
            let full_w = i32::try_from(logical_width)
                .map_err(|_| AstralError::privacy_mask_failed("logical width overflow"))?;
            let full_h = i32::try_from(logical_height)
                .map_err(|_| AstralError::privacy_mask_failed("logical height overflow"))?;
            let covers_full = rects.iter().any(|r| {
                r.x <= 0
                    && r.y <= 0
                    && r.x.saturating_add(r.width) >= full_w
                    && r.y.saturating_add(r.height) >= full_h
            });
            if !covers_full {
                rects.push(RectI32::new(0, 0, full_w, full_h));
            }
        }
        Ok(rects)
    }
}

#[must_use]
pub fn collect_mask_rects(
    elements: &[AccessibilityNode],
    allowed_apps: &[String],
    sensitive_apps: &[String],
    builtin_denylist_enabled: bool,
    mask_padding_px: u32,
) -> Vec<RectI32> {
    let mut rects = Vec::new();
    for node in elements {
        if node.bounds.is_empty() {
            continue;
        }
        let disallowed_app = !matches_app_list(&node.app_id, allowed_apps);
        let custom_sensitive = matches_app_list(&node.app_id, sensitive_apps);
        let builtin_sensitive =
            builtin_denylist_enabled && is_builtin_sensitive_app(&node.app_id, &node.window_title);
        if node.password_field || disallowed_app || custom_sensitive || builtin_sensitive {
            rects.push(node.bounds.expanded(mask_padding_px));
        }
    }
    rects
}

#[must_use]
pub fn scale_logical_rect_to_buffer_xy(
    rect: RectI32,
    scale_x: f32,
    scale_y: f32,
    buf_width: u32,
    buf_height: u32,
) -> Option<(u32, u32, u32, u32)> {
    if rect.is_empty() || buf_width == 0 || buf_height == 0 {
        return None;
    }
    let sx = f64::from(scale_x);
    let sy = f64::from(scale_y);
    if !sx.is_finite() || sx <= 0.0 || !sy.is_finite() || sy <= 0.0 {
        return None;
    }
    let logical_x1 = f64::from(rect.x);
    let logical_y1 = f64::from(rect.y);
    let logical_x2 = f64::from(rect.x.saturating_add(rect.width));
    let logical_y2 = f64::from(rect.y.saturating_add(rect.height));

    let max_w = f64::from(buf_width);
    let max_h = f64::from(buf_height);

    let min_x = (logical_x1 * sx).floor().clamp(0.0, max_w) as u32;
    let min_y = (logical_y1 * sy).floor().clamp(0.0, max_h) as u32;
    let max_x = (logical_x2 * sx).ceil().clamp(0.0, max_w) as u32;
    let max_y = (logical_y2 * sy).ceil().clamp(0.0, max_h) as u32;

    if min_x >= max_x || min_y >= max_y {
        return None;
    }
    Some((min_x, min_y, max_x, max_y))
}

#[must_use]
pub fn scale_logical_rect_to_buffer(
    rect: RectI32,
    scale_factor: f32,
    downscale_ratio: f32,
    buf_width: u32,
    buf_height: u32,
) -> Option<(u32, u32, u32, u32)> {
    let eff = scale_factor * downscale_ratio;
    scale_logical_rect_to_buffer_xy(rect, eff, eff, buf_width, buf_height)
}

pub fn paint_black_rects_bgra(
    bgra: &mut [u8],
    width: u32,
    height: u32,
    scale_x: f32,
    scale_y: f32,
    logical_rects: &[RectI32],
) -> Result<u32, AstralError> {
    let expected = usize::try_from(width)
        .ok()
        .and_then(|w| usize::try_from(height).ok().and_then(|h| w.checked_mul(h)))
        .and_then(|px| px.checked_mul(4))
        .ok_or_else(|| AstralError::privacy_mask_failed("buffer dimension overflow"))?;
    if bgra.len() != expected {
        return Err(AstralError::privacy_mask_failed(
            "BGRA buffer length mismatch during masking",
        ));
    }
    let width_usize = usize::try_from(width)
        .map_err(|_| AstralError::privacy_mask_failed("width conversion failed"))?;
    let mut painted_count: u32 = 0;

    for &rect in logical_rects {
        let Some((min_x, min_y, max_x, max_y)) =
            scale_logical_rect_to_buffer_xy(rect, scale_x, scale_y, width, height)
        else {
            continue;
        };
        painted_count = painted_count.saturating_add(1);
        for y in min_y..max_y {
            let row_offset = usize::try_from(y)
                .ok()
                .and_then(|row| row.checked_mul(width_usize))
                .and_then(|px| px.checked_mul(4))
                .ok_or_else(|| AstralError::privacy_mask_failed("row offset overflow"))?;
            let start_x = usize::try_from(min_x)
                .ok()
                .and_then(|x| x.checked_mul(4))
                .and_then(|off| row_offset.checked_add(off))
                .ok_or_else(|| AstralError::privacy_mask_failed("start offset overflow"))?;
            let end_x = usize::try_from(max_x)
                .ok()
                .and_then(|x| x.checked_mul(4))
                .and_then(|off| row_offset.checked_add(off))
                .ok_or_else(|| AstralError::privacy_mask_failed("end offset overflow"))?;
            let Some(slice) = bgra.get_mut(start_x..end_x) else {
                return Err(AstralError::privacy_mask_failed(
                    "mask slice out of BGRA bounds",
                ));
            };
            for px in slice.chunks_exact_mut(4) {
                px[0] = 0;
                px[1] = 0;
                px[2] = 0;
                px[3] = 255;
            }
        }
    }
    Ok(painted_count)
}

pub struct MaskedPreparedBuffer {
    pub width: u32,
    pub height: u32,
    pub scale_factor: f32,
    pub downscale_ratio: f32,
    pub masked_count: u32,
    pub bgra: Vec<u8>,
}

pub fn prepare_masked_buffer(
    raw: &RawBgraFrame,
    logical_rects: &[RectI32],
    max_width: Option<u32>,
) -> Result<MaskedPreparedBuffer, AstralError> {
    raw.validate()?;
    let mut full_bgra = raw.pixels_bgra.clone();
    let masked_count = paint_black_rects_bgra(
        &mut full_bgra,
        raw.width,
        raw.height,
        raw.scale_factor,
        raw.scale_factor,
        logical_rects,
    )?;

    let (out_width, out_height, downscale_ratio_x, downscale_ratio_y, mut out_bgra) =
        match max_width {
            Some(limit) if raw.width > limit => {
                let ratio_x = (f64::from(limit) / f64::from(raw.width)) as f32;
                let scaled_h = ((f64::from(raw.height) * f64::from(ratio_x)).round() as u32).max(1);
                let ratio_y = (f64::from(scaled_h) / f64::from(raw.height)) as f32;
                let resized =
                    downscale_bgra_box(&full_bgra, raw.width, raw.height, limit, scaled_h)?;
                (limit, scaled_h, ratio_x, ratio_y, resized)
            }
            _ => (raw.width, raw.height, 1.0, 1.0, full_bgra),
        };

    if downscale_ratio_x < 1.0 && !logical_rects.is_empty() {
        paint_black_rects_bgra(
            &mut out_bgra,
            out_width,
            out_height,
            raw.scale_factor * downscale_ratio_x,
            raw.scale_factor * downscale_ratio_y,
            logical_rects,
        )?;
    }

    Ok(MaskedPreparedBuffer {
        width: out_width,
        height: out_height,
        scale_factor: raw.scale_factor,
        downscale_ratio: downscale_ratio_x,
        masked_count,
        bgra: out_bgra,
    })
}

fn downscale_bgra_box(
    src: &[u8],
    src_w: u32,
    src_h: u32,
    dst_w: u32,
    dst_h: u32,
) -> Result<Vec<u8>, AstralError> {
    let dst_len = usize::try_from(dst_w)
        .ok()
        .and_then(|w| usize::try_from(dst_h).ok().and_then(|h| w.checked_mul(h)))
        .and_then(|px| px.checked_mul(4))
        .ok_or_else(|| AstralError::privacy_mask_failed("downscale dimension overflow"))?;
    let mut dst = vec![0u8; dst_len];
    let src_w_usize = usize::try_from(src_w)
        .map_err(|_| AstralError::privacy_mask_failed("src width conversion failed"))?;
    let dst_w_usize = usize::try_from(dst_w)
        .map_err(|_| AstralError::privacy_mask_failed("dst width conversion failed"))?;

    let scale_x = f64::from(src_w) / f64::from(dst_w);
    let scale_y = f64::from(src_h) / f64::from(dst_h);

    for dy in 0..dst_h {
        let sy0 = ((f64::from(dy) * scale_y).floor() as u32).min(src_h.saturating_sub(1));
        let sy1 = ((f64::from(dy + 1) * scale_y).ceil() as u32).clamp(sy0.saturating_add(1), src_h);
        for dx in 0..dst_w {
            let sx0 = ((f64::from(dx) * scale_x).floor() as u32).min(src_w.saturating_sub(1));
            let sx1 =
                ((f64::from(dx + 1) * scale_x).ceil() as u32).clamp(sx0.saturating_add(1), src_w);
            let mut sum_b: u64 = 0;
            let mut sum_g: u64 = 0;
            let mut sum_r: u64 = 0;
            let mut sum_a: u64 = 0;
            let mut count: u64 = 0;

            for sy in sy0..sy1 {
                let row = usize::try_from(sy)
                    .ok()
                    .and_then(|r| r.checked_mul(src_w_usize))
                    .ok_or_else(|| AstralError::privacy_mask_failed("src row overflow"))?;
                for sx in sx0..sx1 {
                    let idx = usize::try_from(sx)
                        .ok()
                        .and_then(|c| row.checked_add(c))
                        .and_then(|px| px.checked_mul(4))
                        .ok_or_else(|| AstralError::privacy_mask_failed("src idx overflow"))?;
                    let Some(px) = src.get(idx..idx + 4) else {
                        return Err(AstralError::privacy_mask_failed(
                            "src pixel out of bounds during downscale",
                        ));
                    };
                    sum_b += u64::from(px[0]);
                    sum_g += u64::from(px[1]);
                    sum_r += u64::from(px[2]);
                    sum_a += u64::from(px[3]);
                    count += 1;
                }
            }
            let dst_idx = usize::try_from(dy)
                .ok()
                .and_then(|r| r.checked_mul(dst_w_usize))
                .and_then(|r| usize::try_from(dx).ok().and_then(|c| r.checked_add(c)))
                .and_then(|px| px.checked_mul(4))
                .ok_or_else(|| AstralError::privacy_mask_failed("dst idx overflow"))?;
            let Some(out_px) = dst.get_mut(dst_idx..dst_idx + 4) else {
                return Err(AstralError::privacy_mask_failed(
                    "dst pixel out of bounds during downscale",
                ));
            };
            let denom = count.max(1);
            out_px[0] = (sum_b / denom) as u8;
            out_px[1] = (sum_g / denom) as u8;
            out_px[2] = (sum_r / denom) as u8;
            out_px[3] = (sum_a / denom) as u8;
        }
    }
    Ok(dst)
}

pub fn encode_bgra_image(
    width: u32,
    height: u32,
    bgra: &[u8],
    format: CaptureFormat,
    jpeg_quality: Option<u8>,
) -> Result<Vec<u8>, AstralError> {
    let pixel_count = usize::try_from(width)
        .ok()
        .and_then(|w| usize::try_from(height).ok().and_then(|h| w.checked_mul(h)))
        .ok_or_else(|| AstralError::privacy_mask_failed("encode dimension overflow"))?;
    let expected = pixel_count
        .checked_mul(4)
        .ok_or_else(|| AstralError::privacy_mask_failed("encode buffer size overflow"))?;
    if bgra.len() != expected {
        return Err(AstralError::privacy_mask_failed(
            "BGRA buffer length mismatch during encode",
        ));
    }

    let mut encoded = Vec::new();
    match format {
        CaptureFormat::Png => {
            let mut rgba = Vec::with_capacity(expected);
            for px in bgra.chunks_exact(4) {
                rgba.push(px[2]);
                rgba.push(px[1]);
                rgba.push(px[0]);
                rgba.push(px[3]);
            }
            let encoder = PngEncoder::new(Cursor::new(&mut encoded));
            encoder
                .write_image(&rgba, width, height, ColorType::Rgba8.into())
                .map_err(|err| AstralError::internal(format!("png encode failed: {err}")))?;
        }
        CaptureFormat::Jpeg => {
            let rgb_len = pixel_count
                .checked_mul(3)
                .ok_or_else(|| AstralError::privacy_mask_failed("rgb buffer overflow"))?;
            let mut rgb = Vec::with_capacity(rgb_len);
            for px in bgra.chunks_exact(4) {
                rgb.push(px[2]);
                rgb.push(px[1]);
                rgb.push(px[0]);
            }
            let quality = jpeg_quality.unwrap_or(DEFAULT_JPEG_QUALITY);
            let mut encoder = JpegEncoder::new_with_quality(&mut encoded, quality);
            encoder
                .encode(&rgb, width, height, ColorType::Rgb8.into())
                .map_err(|err| AstralError::internal(format!("jpeg encode failed: {err}")))?;
        }
    }
    Ok(encoded)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn make_solid_bgra(width: u32, height: u32, scale_factor: f32, bgra: [u8; 4]) -> RawBgraFrame {
        let mut pixels = Vec::with_capacity((width * height * 4) as usize);
        for _ in 0..(width * height) {
            pixels.extend_from_slice(&bgra);
        }
        RawBgraFrame {
            width,
            height,
            scale_factor,
            overlay_excluded: true,
            pixels_bgra: pixels,
        }
    }

    #[test]
    fn hidpi_2x_and_downscale_mask_password_pixels_pure_black_before_encoding() {
        let raw = make_solid_bgra(2000, 1000, 2.0, [255, 255, 255, 255]);
        let elements = vec![AccessibilityNode {
            ref_id: "n1".to_string(),
            role: "textfield".to_string(),
            name: "Password".to_string(),
            app_id: "com.example.app".to_string(),
            window_title: "Login".to_string(),
            bounds: RectI32::new(100, 50, 120, 30),
            editable: true,
            password_field: true,
            depth: 1,
        }];
        let rects = collect_mask_rects(&elements, &["com.example.app".to_string()], &[], true, 4);
        assert_eq!(rects.len(), 1);
        assert_eq!(rects[0], RectI32::new(96, 46, 128, 38));

        let prepared = match prepare_masked_buffer(&raw, &rects, Some(1000)) {
            Ok(p) => p,
            Err(err) => panic!("prepare_masked_buffer failed: {err}"),
        };
        assert_eq!(prepared.width, 1000);
        assert_eq!(prepared.height, 500);
        assert!((prepared.downscale_ratio - 0.5).abs() < 1e-6);
        assert_eq!(prepared.masked_count, 1);

        let png = match encode_bgra_image(
            prepared.width,
            prepared.height,
            &prepared.bgra,
            CaptureFormat::Png,
            None,
        ) {
            Ok(bytes) => bytes,
            Err(err) => panic!("png encode failed: {err}"),
        };
        let decoded = match image::load_from_memory(&png) {
            Ok(img) => img.to_rgba8(),
            Err(err) => panic!("png decode failed: {err}"),
        };

        for y in 46..84 {
            for x in 96..224 {
                let px = decoded.get_pixel(x, y);
                assert_eq!(px.0, [0, 0, 0, 255], "expected black at ({x},{y})");
            }
        }
        let outside = decoded.get_pixel(10, 10);
        assert_eq!(outside.0, [255, 255, 255, 255]);
    }

    #[test]
    fn masks_non_allowlisted_and_builtin_sensitive_apps_and_incognito_windows() {
        let elements = vec![
            AccessibilityNode {
                ref_id: "ok".to_string(),
                role: "window".to_string(),
                name: "Main".to_string(),
                app_id: "com.example.editor".to_string(),
                window_title: "Notes".to_string(),
                bounds: RectI32::new(0, 0, 100, 100),
                editable: false,
                password_field: false,
                depth: 0,
            },
            AccessibilityNode {
                ref_id: "pw_mgr".to_string(),
                role: "window".to_string(),
                name: "Vault".to_string(),
                app_id: "com.1password.1password".to_string(),
                window_title: "1Password".to_string(),
                bounds: RectI32::new(10, 10, 50, 50),
                editable: false,
                password_field: false,
                depth: 0,
            },
            AccessibilityNode {
                ref_id: "incognito".to_string(),
                role: "window".to_string(),
                name: "Browser".to_string(),
                app_id: "com.example.editor".to_string(),
                window_title: "Bank - Incognito".to_string(),
                bounds: RectI32::new(20, 20, 40, 40),
                editable: false,
                password_field: false,
                depth: 0,
            },
        ];
        let rects = collect_mask_rects(
            &elements,
            &[
                "com.example.editor".to_string(),
                "com.1password.1password".to_string(),
            ],
            &[],
            true,
            0,
        );
        assert_eq!(rects.len(), 2);
        assert_eq!(rects[0], RectI32::new(10, 10, 50, 50));
        assert_eq!(rects[1], RectI32::new(20, 20, 40, 40));
    }

    #[test]
    fn hidpi_2x_without_downscale_and_1x_downscale_and_fractional_scale_mask_exact_pixels() {
        let raw_2x = make_solid_bgra(600, 400, 2.0, [255, 255, 255, 255]);
        let rects_2x = vec![RectI32::new(50, 40, 60, 20)];
        let prep_2x = match prepare_masked_buffer(&raw_2x, &rects_2x, None) {
            Ok(p) => p,
            Err(err) => panic!("2x prepare failed: {err}"),
        };
        assert_eq!(prep_2x.width, 600);
        assert_eq!(prep_2x.downscale_ratio, 1.0);
        let png_2x = match encode_bgra_image(600, 400, &prep_2x.bgra, CaptureFormat::Png, None) {
            Ok(b) => b,
            Err(err) => panic!("2x encode failed: {err}"),
        };
        let img_2x = match image::load_from_memory(&png_2x) {
            Ok(i) => i.to_rgba8(),
            Err(err) => panic!("2x decode failed: {err}"),
        };
        for y in 80..120 {
            for x in 100..220 {
                assert_eq!(img_2x.get_pixel(x, y).0, [0, 0, 0, 255]);
            }
        }
        assert_eq!(img_2x.get_pixel(99, 80).0, [255, 255, 255, 255]);
        assert_eq!(img_2x.get_pixel(220, 80).0, [255, 255, 255, 255]);

        let raw_1x = make_solid_bgra(1280, 720, 1.0, [200, 200, 200, 255]);
        let rects_1x = vec![RectI32::new(200, 100, 100, 60)];
        let prep_1x = match prepare_masked_buffer(&raw_1x, &rects_1x, Some(640)) {
            Ok(p) => p,
            Err(err) => panic!("1x downscale prepare failed: {err}"),
        };
        assert_eq!(prep_1x.width, 640);
        assert_eq!(prep_1x.height, 360);
        for y in 50..80 {
            for x in 100..150 {
                let idx = ((y * 640 + x) * 4) as usize;
                assert_eq!(&prep_1x.bgra[idx..idx + 4], &[0, 0, 0, 255]);
            }
        }
        let outside_idx = ((10 * 640 + 10) * 4) as usize;
        assert_eq!(
            &prep_1x.bgra[outside_idx..outside_idx + 4],
            &[200, 200, 200, 255]
        );

        let scaled_15 =
            scale_logical_rect_to_buffer_xy(RectI32::new(11, 11, 5, 5), 1.5, 1.5, 100, 100);
        assert_eq!(scaled_15, Some((16, 16, 24, 24)));

        let empty_app_nodes = vec![AccessibilityNode {
            ref_id: "unknown".to_string(),
            role: "window".to_string(),
            name: "Unknown".to_string(),
            app_id: String::new(),
            window_title: String::new(),
            bounds: RectI32::new(0, 0, 50, 50),
            editable: false,
            password_field: false,
            depth: 0,
        }];
        let masked_empty = collect_mask_rects(
            &empty_app_nodes,
            &["com.example.allowed".to_string()],
            &[],
            true,
            0,
        );
        assert_eq!(masked_empty, vec![RectI32::new(0, 0, 50, 50)]);
    }

    #[test]
    fn privacy_shield_masks_builtin_managers_custom_sensitive_and_fails_closed_on_sparse_ax() {
        let shield = PrivacyShield::new(
            vec![
                "com.example.browser".to_string(),
                "com.bitwarden.desktop".to_string(),
            ],
            vec!["com.mybank.app".to_string()],
            true,
            2,
        );
        assert!(shield.is_app_sensitive("com.1password.1password", ""));
        assert!(shield.is_app_sensitive("com.bitwarden.desktop", ""));
        assert!(shield.is_app_sensitive("org.keepassxc.KeePassXC", ""));
        assert!(shield.is_app_sensitive("com.apple.keychainaccess", ""));
        assert!(shield.is_app_sensitive("Keychain Access", ""));
        assert!(shield.is_app_sensitive("Passwords", ""));
        assert!(shield.is_app_sensitive("Apple Passwords", ""));
        assert!(shield.is_app_sensitive("CredentialManager", ""));
        assert!(shield.is_app_sensitive("explorer.exe", "Windows Credential Manager"));
        assert!(shield.is_app_sensitive("gnome-keyring", ""));
        assert!(shield.is_app_sensitive("com.example.browser", "Portal - InPrivate"));
        assert!(shield.is_app_sensitive("com.example.browser", "Private Browsing"));
        assert!(shield.is_app_sensitive("com.mybank.app", "Checking"));
        assert!(!shield.is_app_sensitive("com.example.browser", "Docs"));

        let empty_snap = AccessibilitySnapshot {
            focused_app: String::new(),
            focused_ref: String::new(),
            elements: Vec::new(),
            truncated: false,
        };
        assert_eq!(
            shield
                .collect_snapshot_mask_rects(&empty_snap, 640, 480)
                .err()
                .map(|e| e.code()),
            Some(crate::error::AstralErrorCode::PrivacyMaskFailed)
        );

        let sparse_incognito = AccessibilitySnapshot {
            focused_app: "com.example.browser".to_string(),
            focused_ref: "win_1".to_string(),
            elements: vec![AccessibilityNode {
                ref_id: "win_1".to_string(),
                role: "window".to_string(),
                name: "Incognito".to_string(),
                app_id: "com.example.browser".to_string(),
                window_title: "Bank - Incognito".to_string(),
                bounds: RectI32::new(0, 0, 0, 0),
                editable: false,
                password_field: false,
                depth: 0,
            }],
            truncated: false,
        };
        let incog_rects = match shield.collect_snapshot_mask_rects(&sparse_incognito, 640, 480) {
            Ok(r) => r,
            Err(err) => panic!("sparse incognito mask failed: {err}"),
        };
        assert_eq!(incog_rects, vec![RectI32::new(0, 0, 640, 480)]);

        let sparse_sensitive = AccessibilitySnapshot {
            focused_app: "com.bitwarden.desktop".to_string(),
            focused_ref: String::new(),
            elements: Vec::new(),
            truncated: false,
        };
        let rects = match shield.collect_snapshot_mask_rects(&sparse_sensitive, 640, 480) {
            Ok(r) => r,
            Err(err) => panic!("collect_snapshot_mask_rects failed: {err}"),
        };
        assert_eq!(rects, vec![RectI32::new(0, 0, 640, 480)]);

        let raw = make_solid_bgra(640, 480, 1.0, [240, 120, 60, 255]);
        let prepared = match prepare_masked_buffer(&raw, &rects, None) {
            Ok(p) => p,
            Err(err) => panic!("prepare_masked_buffer failed: {err}"),
        };
        assert!(prepared.bgra.chunks_exact(4).all(|px| px == [0, 0, 0, 255]));

        let disabled_shield = PrivacyShield::new(
            vec!["com.bitwarden.desktop".to_string()],
            vec!["com.mybank.app".to_string()],
            false,
            0,
        );
        assert!(!disabled_shield.is_app_sensitive("com.bitwarden.desktop", ""));
        assert!(disabled_shield.is_app_sensitive("com.mybank.app", ""));
    }
}
