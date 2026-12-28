// Validasi posisi & ukuran jendela tersimpan terhadap layar yang benar-benar
// ada saat ini (monitor bisa dicabut / resolusi berubah antar-sesi).
const DEFAULT_BOUNDS = { width: 1280, height: 860 };
const MIN_WIDTH = 400;
const MIN_HEIGHT = 300;
const MIN_VISIBLE_W = 120;
const MIN_VISIBLE_H = 60;

function normRect(d) {
  const r = d && (d.workArea || d);
  if (!r) return null;
  const x = Number(r.x);
  const y = Number(r.y);
  const width = Number(r.width);
  const height = Number(r.height);
  if (![x, y, width, height].every(Number.isFinite) || width <= 0 || height <= 0) return null;
  return { x, y, width, height };
}

function overlap(a, b) {
  const w = Math.min(a.x + a.width, b.x + b.width) - Math.max(a.x, b.x);
  const h = Math.min(a.y + a.height, b.y + b.height) - Math.max(a.y, b.y);
  return { w: Math.max(0, w), h: Math.max(0, h) };
}

// displays: array workArea (elemen pertama = display utama).
function resolveWindowBounds(saved, displays) {
  const list = (Array.isArray(displays) ? displays : []).map(normRect).filter(Boolean);
  const primary = list[0] || { x: 0, y: 0, ...DEFAULT_BOUNDS };
  const src = saved && typeof saved === "object" ? saved : {};

  let width = Number.isFinite(src.width) ? Math.round(src.width) : DEFAULT_BOUNDS.width;
  let height = Number.isFinite(src.height) ? Math.round(src.height) : DEFAULT_BOUNDS.height;
  width = Math.max(MIN_WIDTH, Math.min(width, Math.max(MIN_WIDTH, primary.width)));
  height = Math.max(MIN_HEIGHT, Math.min(height, Math.max(MIN_HEIGHT, primary.height)));

  if (Number.isFinite(src.x) && Number.isFinite(src.y)) {
    const rect = { x: Math.round(src.x), y: Math.round(src.y), width, height };
    // Posisi tersimpan hanya dipakai bila bagian jendela cukup terlihat.
    const visible = list.some((d) => {
      const o = overlap(rect, d);
      return o.w >= Math.min(MIN_VISIBLE_W, width) && o.h >= Math.min(MIN_VISIBLE_H, height);
    });
    if (visible || list.length === 0) return rect;
  }

  return {
    x: Math.round(primary.x + (primary.width - width) / 2),
    y: Math.round(primary.y + (primary.height - height) / 2),
    width,
    height,
  };
}

module.exports = { resolveWindowBounds, DEFAULT_BOUNDS };
