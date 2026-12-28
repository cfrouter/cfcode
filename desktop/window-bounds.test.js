const test = require("node:test");
const assert = require("node:assert/strict");
const { resolveWindowBounds } = require("./window-bounds");

const MD = [{ workArea: { x: 0, y: 0, width: 1920, height: 1080 } }];

test("posisi tersimpan yang terlihat dipertahankan", () => {
  const b = resolveWindowBounds({ x: 100, y: 80, width: 1280, height: 860 }, MD);
  assert.deepEqual(b, { x: 100, y: 80, width: 1280, height: 860 });
});

test("posisi di luar semua layar dipusatkan ke layar utama", () => {
  const b = resolveWindowBounds({ x: 9000, y: 9000, width: 1280, height: 860 }, MD);
  assert.deepEqual(b, { x: 320, y: 110, width: 1280, height: 860 });
});

test("hanya sebagian kecil terlihat tetap dipusatkan", () => {
  // 10px dari jendela masih di layar → dianggap tidak cukup terlihat.
  const b = resolveWindowBounds({ x: 1910, y: 0, width: 1280, height: 860 }, MD);
  assert.deepEqual(b, { x: 320, y: 110, width: 1280, height: 860 });
});

test("tanpa x/y dipusatkan di layar utama", () => {
  const b = resolveWindowBounds({ width: 1280, height: 860 }, MD);
  assert.deepEqual(b, { x: 320, y: 110, width: 1280, height: 860 });
});

test("ukuran terlalu besar dipangkas ke ukuran layar utama", () => {
  const b = resolveWindowBounds({ width: 5000, height: 4000 }, MD);
  assert.deepEqual(b, { x: 0, y: 0, width: 1920, height: 1080 });
});

test("ukuran minimal dihormati", () => {
  const b = resolveWindowBounds({ width: 100, height: 50 }, MD);
  assert.equal(b.width, 400);
  assert.equal(b.height, 300);
});

test("posisi di monitor kedua yang masih ada dipertahankan", () => {
  const two = [
    { workArea: { x: 0, y: 0, width: 1920, height: 1080 } },
    { workArea: { x: 1920, y: 0, width: 2560, height: 1440 } },
  ];
  const b = resolveWindowBounds({ x: 2200, y: 200, width: 1280, height: 860 }, two);
  assert.deepEqual(b, { x: 2200, y: 200, width: 1280, height: 860 });
});

test("monitor kedua dicabut → jendela kembali ke layar utama", () => {
  const b = resolveWindowBounds({ x: 2200, y: 200, width: 1280, height: 860 }, MD);
  assert.deepEqual(b, { x: 320, y: 110, width: 1280, height: 860 });
});

test("input rusak tidak melempar", () => {
  assert.deepEqual(resolveWindowBounds(null, MD), { x: 320, y: 110, width: 1280, height: 860 });
  assert.deepEqual(resolveWindowBounds({ x: "a", width: NaN }, []), { x: 0, y: 0, width: 1280, height: 860 });
});
