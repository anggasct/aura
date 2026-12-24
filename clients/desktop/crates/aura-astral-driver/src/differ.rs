use crate::error::AstralError;
use crate::model::RectI32;

pub const GRID_COLS: usize = 64;
pub const GRID_ROWS: usize = 36;
const GRID_CELLS: usize = GRID_COLS * GRID_ROWS;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DiffResult {
    pub changed: bool,
    pub dirty_rects: Vec<RectI32>,
    pub perceptual_hash: String,
}

#[derive(Debug, Default)]
pub struct FrameDiffer {
    prev_width: u32,
    prev_height: u32,
    prev_cells: Option<[u64; GRID_CELLS]>,
}

impl FrameDiffer {
    #[must_use]
    pub fn new() -> Self {
        Self::default()
    }

    pub fn reset(&mut self) {
        self.prev_width = 0;
        self.prev_height = 0;
        self.prev_cells = None;
    }

    pub fn diff_bgra(
        &mut self,
        width: u32,
        height: u32,
        scale_factor: f32,
        downscale_ratio: f32,
        bgra: &[u8],
        force_keyframe: bool,
    ) -> Result<DiffResult, AstralError> {
        if width == 0 || height == 0 {
            return Err(AstralError::privacy_mask_failed(
                "frame differ requires positive dimensions",
            ));
        }
        let expected = usize::try_from(width)
            .ok()
            .and_then(|w| usize::try_from(height).ok().and_then(|h| w.checked_mul(h)))
            .and_then(|px| px.checked_mul(4))
            .ok_or_else(|| AstralError::privacy_mask_failed("frame differ size overflow"))?;
        if bgra.len() != expected {
            return Err(AstralError::privacy_mask_failed(
                "frame differ BGRA length mismatch",
            ));
        }

        let cells = compute_grid_hashes(width, height, bgra)?;
        let perceptual_hash = compute_dhash_hex(width, height, bgra)?;

        let effective_scale = (f64::from(scale_factor) * f64::from(downscale_ratio)).max(1e-6);
        let logical_w = (f64::from(width) / effective_scale).round().max(1.0) as i32;
        let logical_h = (f64::from(height) / effective_scale).round().max(1.0) as i32;

        let previous = self.prev_cells;
        let same_dims = self.prev_width == width && self.prev_height == height;
        self.prev_width = width;
        self.prev_height = height;
        self.prev_cells = Some(cells);

        let Some(prev_cells) = previous else {
            return Ok(DiffResult {
                changed: true,
                dirty_rects: vec![RectI32::new(0, 0, logical_w, logical_h)],
                perceptual_hash,
            });
        };

        if !same_dims {
            return Ok(DiffResult {
                changed: true,
                dirty_rects: vec![RectI32::new(0, 0, logical_w, logical_h)],
                perceptual_hash,
            });
        }

        let mut dirty_mask = [false; GRID_CELLS];
        let mut any_dirty = false;
        for idx in 0..GRID_CELLS {
            if cells[idx] != prev_cells[idx] {
                dirty_mask[idx] = true;
                any_dirty = true;
            }
        }

        if !any_dirty && !force_keyframe {
            return Ok(DiffResult {
                changed: false,
                dirty_rects: Vec::new(),
                perceptual_hash,
            });
        }

        if !any_dirty && force_keyframe {
            return Ok(DiffResult {
                changed: true,
                dirty_rects: vec![RectI32::new(0, 0, logical_w, logical_h)],
                perceptual_hash,
            });
        }

        let dirty_rects = merge_dirty_cells(&dirty_mask, width, height, effective_scale);
        Ok(DiffResult {
            changed: true,
            dirty_rects,
            perceptual_hash,
        })
    }
}

fn compute_grid_hashes(
    width: u32,
    height: u32,
    bgra: &[u8],
) -> Result<[u64; GRID_CELLS], AstralError> {
    let mut hashes = [0xcbf2_9ce4_8422_2325u64; GRID_CELLS];
    let w_usize = usize::try_from(width)
        .map_err(|_| AstralError::privacy_mask_failed("width conversion failed"))?;
    let h_usize = usize::try_from(height)
        .map_err(|_| AstralError::privacy_mask_failed("height conversion failed"))?;

    let stride_x = (w_usize / 256).max(1);
    let stride_y = (h_usize / 144).max(1);

    let mut y = 0usize;
    while y < h_usize {
        let gy = ((y * GRID_ROWS) / h_usize).min(GRID_ROWS - 1);
        let row_base = y
            .checked_mul(w_usize)
            .ok_or_else(|| AstralError::privacy_mask_failed("grid row overflow"))?;
        let mut x = 0usize;
        while x < w_usize {
            let gx = ((x * GRID_COLS) / w_usize).min(GRID_COLS - 1);
            let px_idx = row_base
                .checked_add(x)
                .and_then(|p| p.checked_mul(4))
                .ok_or_else(|| AstralError::privacy_mask_failed("grid pixel overflow"))?;
            let Some(px) = bgra.get(px_idx..px_idx + 4) else {
                return Err(AstralError::privacy_mask_failed("grid pixel out of bounds"));
            };
            let luma =
                (u64::from(px[2]) * 77 + u64::from(px[1]) * 150 + u64::from(px[0]) * 29) >> 8;
            let cell_idx = gy * GRID_COLS + gx;
            hashes[cell_idx] ^= luma;
            hashes[cell_idx] = hashes[cell_idx].wrapping_mul(0x0100_0000_01b3);
            x += stride_x;
        }
        y += stride_y;
    }
    Ok(hashes)
}

fn merge_dirty_cells(
    dirty_mask: &[bool; GRID_CELLS],
    width: u32,
    height: u32,
    effective_scale: f64,
) -> Vec<RectI32> {
    let mut visited = [false; GRID_CELLS];
    let mut rects = Vec::new();
    let cell_w = f64::from(width) / (GRID_COLS as f64);
    let cell_h = f64::from(height) / (GRID_ROWS as f64);

    for gy in 0..GRID_ROWS {
        for gx in 0..GRID_COLS {
            let start_idx = gy * GRID_COLS + gx;
            if !dirty_mask[start_idx] || visited[start_idx] {
                continue;
            }
            let mut end_x = gx + 1;
            while end_x < GRID_COLS
                && dirty_mask[gy * GRID_COLS + end_x]
                && !visited[gy * GRID_COLS + end_x]
            {
                end_x += 1;
            }
            let mut end_y = gy + 1;
            'rows: while end_y < GRID_ROWS {
                for cx in gx..end_x {
                    let idx = end_y * GRID_COLS + cx;
                    if !dirty_mask[idx] || visited[idx] {
                        break 'rows;
                    }
                }
                end_y += 1;
            }
            for cy in gy..end_y {
                for cx in gx..end_x {
                    visited[cy * GRID_COLS + cx] = true;
                }
            }
            let px_x0 = (gx as f64) * cell_w;
            let px_y0 = (gy as f64) * cell_h;
            let px_x1 = (end_x as f64) * cell_w;
            let px_y1 = (end_y as f64) * cell_h;

            let lx0 = (px_x0 / effective_scale).floor() as i32;
            let ly0 = (px_y0 / effective_scale).floor() as i32;
            let lx1 = (px_x1 / effective_scale).ceil() as i32;
            let ly1 = (px_y1 / effective_scale).ceil() as i32;
            let rect = RectI32::new(lx0, ly0, (lx1 - lx0).max(1), (ly1 - ly0).max(1));
            rects.push(rect);
        }
    }
    rects
}

fn compute_dhash_hex(width: u32, height: u32, bgra: &[u8]) -> Result<String, AstralError> {
    let w_usize = usize::try_from(width)
        .map_err(|_| AstralError::privacy_mask_failed("dhash width conversion failed"))?;
    let h_usize = usize::try_from(height)
        .map_err(|_| AstralError::privacy_mask_failed("dhash height conversion failed"))?;

    let mut samples = [0u32; 9 * 8];
    for sy in 0..8usize {
        let py = ((sy * h_usize) / 8).min(h_usize - 1);
        for sx in 0..9usize {
            let px = ((sx * w_usize) / 9).min(w_usize - 1);
            let idx = (py * w_usize + px) * 4;
            let Some(p) = bgra.get(idx..idx + 4) else {
                return Err(AstralError::privacy_mask_failed(
                    "dhash sample out of bounds",
                ));
            };
            let luma = (u32::from(p[2]) * 77 + u32::from(p[1]) * 150 + u32::from(p[0]) * 29) >> 8;
            samples[sy * 9 + sx] = luma;
        }
    }

    let mut bits: u64 = 0;
    for sy in 0..8usize {
        for sx in 0..8usize {
            let left = samples[sy * 9 + sx];
            let right = samples[sy * 9 + sx + 1];
            if left > right {
                bits |= 1u64 << (sy * 8 + sx);
            }
        }
    }
    Ok(format!("{bits:016x}"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn identical_frames_report_unchanged_and_mutated_region_reports_dirty_rect() {
        let mut differ = FrameDiffer::new();
        let width = 640u32;
        let height = 360u32;
        let mut frame = vec![128u8; (width * height * 4) as usize];

        let first = match differ.diff_bgra(width, height, 1.0, 1.0, &frame, false) {
            Ok(res) => res,
            Err(err) => panic!("first diff failed: {err}"),
        };
        assert!(first.changed);
        assert_eq!(first.perceptual_hash.len(), 16);

        let second = match differ.diff_bgra(width, height, 1.0, 1.0, &frame, false) {
            Ok(res) => res,
            Err(err) => panic!("second diff failed: {err}"),
        };
        assert!(!second.changed);
        assert!(second.dirty_rects.is_empty());

        for y in 100..132u32 {
            for x in 200..232u32 {
                let idx = ((y * width + x) * 4) as usize;
                frame[idx] = 250;
                frame[idx + 1] = 20;
                frame[idx + 2] = 20;
                frame[idx + 3] = 255;
            }
        }

        let third = match differ.diff_bgra(width, height, 1.0, 1.0, &frame, false) {
            Ok(res) => res,
            Err(err) => panic!("third diff failed: {err}"),
        };
        assert!(third.changed);
        assert!(!third.dirty_rects.is_empty());
        assert!(third.dirty_rects.iter().any(|r| r.contains_point(216, 116)));
    }
}
