import { mkdirSync, copyFileSync, writeFileSync, rmSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { deflateSync } from 'node:zlib';
import esbuild from 'esbuild';

const __dirname = dirname(fileURLToPath(import.meta.url));
const srcDir = join(__dirname, 'src');
const manifestsDir = join(__dirname, 'manifests');
const iconsDir = join(__dirname, 'icons');
const distRoot = join(__dirname, 'dist');

// CRC32 table for valid PNG chunks without external native image dependencies.
const crcTable = (() => {
  const table = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) {
      c = (c & 1) !== 0 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    }
    table[n] = c >>> 0;
  }
  return table;
})();

function crc32(buf) {
  let c = 0xffffffff;
  for (let i = 0; i < buf.length; i++) {
    c = crcTable[(c ^ buf[i]) & 0xff] ^ (c >>> 8);
  }
  return (c ^ 0xffffffff) >>> 0;
}

function pngChunk(type, data) {
  const typeBuf = Buffer.from(type, 'ascii');
  const lenBuf = Buffer.alloc(4);
  lenBuf.writeUInt32BE(data.length, 0);
  const crcInput = Buffer.concat([typeBuf, data]);
  const crcBuf = Buffer.alloc(4);
  crcBuf.writeUInt32BE(crc32(crcInput), 0);
  return Buffer.concat([lenBuf, typeBuf, data, crcBuf]);
}

function renderNexoraIconPNG(size) {
  const raw = Buffer.alloc(size * (1 + size * 4));
  const rCorner = size * 0.22;

  for (let y = 0; y < size; y++) {
    const rowOff = y * (1 + size * 4);
    raw[rowOff] = 0; // filter type 0
    for (let x = 0; x < size; x++) {
      const px = rowOff + 1 + x * 4;
      const nx = x / (size - 1);
      const ny = y / (size - 1);

      // Rounded-square alpha mask
      const dx = Math.max(rCorner - x, 0, x - (size - 1 - rCorner));
      const dy = Math.max(rCorner - y, 0, y - (size - 1 - rCorner));
      const dist = Math.hypot(dx, dy);
      if (dist > rCorner + 0.5) {
        raw[px] = 0;
        raw[px + 1] = 0;
        raw[px + 2] = 0;
        raw[px + 3] = 0;
        continue;
      }

      // Deep slate-cyan gradient background
      let r = Math.round(11 + nx * 10);
      let g = Math.round(20 + ny * 35);
      let b = Math.round(42 + (nx + ny) * 32);
      const a = 255;

      // Stylised bright cyan "N" monogram inside central safe box
      const inBox = nx >= 0.24 && nx <= 0.76 && ny >= 0.22 && ny <= 0.78;
      if (inBox) {
        const bx = (nx - 0.24) / 0.52;
        const by = (ny - 0.22) / 0.56;
        const leftStem = bx <= 0.22;
        const rightStem = bx >= 0.78;
        const diag = Math.abs(bx - by) <= 0.14;
        if (leftStem || rightStem || diag) {
          r = Math.round(34 + nx * 30);
          g = Math.round(211 - ny * 40);
          b = Math.round(238);
        }
      }

      raw[px] = r;
      raw[px + 1] = g;
      raw[px + 2] = b;
      raw[px + 3] = a;
    }
  }

  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(size, 0);
  ihdr.writeUInt32BE(size, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 6; // RGBA
  ihdr[10] = 0;
  ihdr[11] = 0;
  ihdr[12] = 0;

  const signature = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  return Buffer.concat([
    signature,
    pngChunk('IHDR', ihdr),
    pngChunk('IDAT', deflateSync(raw)),
    pngChunk('IEND', Buffer.alloc(0)),
  ]);
}

async function build() {
  mkdirSync(iconsDir, { recursive: true });
  const iconSizes = [16, 48, 128];
  for (const s of iconSizes) {
    writeFileSync(join(iconsDir, `icon-${s}.png`), renderNexoraIconPNG(s));
  }

  rmSync(distRoot, { recursive: true, force: true });

  const targets = ['chrome', 'edge', 'firefox'];
  for (const target of targets) {
    const outDir = join(distRoot, target);
    const outIcons = join(outDir, 'icons');
    mkdirSync(outIcons, { recursive: true });

    await esbuild.build({
      entryPoints: {
        background: join(srcDir, 'background', 'service_worker.ts'),
        popup: join(srcDir, 'popup', 'popup.ts'),
      },
      outdir: outDir,
      bundle: true,
      format: 'esm',
      target: 'es2022',
      platform: 'browser',
      minify: false,
      sourcemap: false,
    });

    await esbuild.build({
      entryPoints: {
        content: join(srcDir, 'content', 'overlay.ts'),
      },
      outdir: outDir,
      bundle: true,
      format: 'iife',
      target: 'es2022',
      platform: 'browser',
      minify: false,
      sourcemap: false,
    });

    copyFileSync(join(manifestsDir, `${target}.json`), join(outDir, 'manifest.json'));
    copyFileSync(join(srcDir, 'popup', 'popup.html'), join(outDir, 'popup.html'));
    copyFileSync(join(srcDir, 'popup', 'popup.css'), join(outDir, 'popup.css'));
    for (const s of iconSizes) {
      copyFileSync(join(iconsDir, `icon-${s}.png`), join(outIcons, `icon-${s}.png`));
    }
  }

  console.log('Built Nexora MV3 extension targets:', targets.join(', '));
}

build().catch((err) => {
  console.error(err);
  process.exit(1);
});
