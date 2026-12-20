// ISO/IEC 18004 Byte-Mode QR Code encoder (Versions 1..20, ECC Level L).
// Implements GF(256) Reed-Solomon error correction, finder/alignment/timing patterns,
// BCH(15,5) format and BCH(18,6) version info, and ISO mask selection (0..7).

interface QrVersionParams {
  version: number;
  totalCodewords: number;
  ecCodewordsPerBlock: number;
  blocksGroup1: number;
  dataCodewordsGroup1: number;
  blocksGroup2: number;
  dataCodewordsGroup2: number;
}

const QR_VERSION_TABLE_L: QrVersionParams[] = [
  { version: 1, totalCodewords: 26, ecCodewordsPerBlock: 7, blocksGroup1: 1, dataCodewordsGroup1: 19, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 2, totalCodewords: 44, ecCodewordsPerBlock: 10, blocksGroup1: 1, dataCodewordsGroup1: 34, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 3, totalCodewords: 70, ecCodewordsPerBlock: 15, blocksGroup1: 1, dataCodewordsGroup1: 55, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 4, totalCodewords: 100, ecCodewordsPerBlock: 20, blocksGroup1: 1, dataCodewordsGroup1: 80, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 5, totalCodewords: 134, ecCodewordsPerBlock: 26, blocksGroup1: 1, dataCodewordsGroup1: 108, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 6, totalCodewords: 172, ecCodewordsPerBlock: 18, blocksGroup1: 2, dataCodewordsGroup1: 68, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 7, totalCodewords: 196, ecCodewordsPerBlock: 20, blocksGroup1: 2, dataCodewordsGroup1: 78, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 8, totalCodewords: 242, ecCodewordsPerBlock: 24, blocksGroup1: 2, dataCodewordsGroup1: 97, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 9, totalCodewords: 292, ecCodewordsPerBlock: 30, blocksGroup1: 2, dataCodewordsGroup1: 116, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 10, totalCodewords: 346, ecCodewordsPerBlock: 18, blocksGroup1: 2, dataCodewordsGroup1: 68, blocksGroup2: 2, dataCodewordsGroup2: 69 },
  { version: 11, totalCodewords: 404, ecCodewordsPerBlock: 20, blocksGroup1: 4, dataCodewordsGroup1: 81, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 12, totalCodewords: 466, ecCodewordsPerBlock: 24, blocksGroup1: 2, dataCodewordsGroup1: 92, blocksGroup2: 2, dataCodewordsGroup2: 93 },
  { version: 13, totalCodewords: 532, ecCodewordsPerBlock: 26, blocksGroup1: 4, dataCodewordsGroup1: 107, blocksGroup2: 0, dataCodewordsGroup2: 0 },
  { version: 14, totalCodewords: 581, ecCodewordsPerBlock: 30, blocksGroup1: 3, dataCodewordsGroup1: 115, blocksGroup2: 1, dataCodewordsGroup2: 116 },
  { version: 15, totalCodewords: 655, ecCodewordsPerBlock: 22, blocksGroup1: 5, dataCodewordsGroup1: 87, blocksGroup2: 1, dataCodewordsGroup2: 88 },
  { version: 16, totalCodewords: 733, ecCodewordsPerBlock: 24, blocksGroup1: 5, dataCodewordsGroup1: 98, blocksGroup2: 1, dataCodewordsGroup2: 99 },
  { version: 17, totalCodewords: 815, ecCodewordsPerBlock: 28, blocksGroup1: 1, dataCodewordsGroup1: 107, blocksGroup2: 5, dataCodewordsGroup2: 108 },
  { version: 18, totalCodewords: 901, ecCodewordsPerBlock: 30, blocksGroup1: 5, dataCodewordsGroup1: 120, blocksGroup2: 1, dataCodewordsGroup2: 121 },
  { version: 19, totalCodewords: 991, ecCodewordsPerBlock: 28, blocksGroup1: 3, dataCodewordsGroup1: 113, blocksGroup2: 4, dataCodewordsGroup2: 114 },
  { version: 20, totalCodewords: 1085, ecCodewordsPerBlock: 28, blocksGroup1: 3, dataCodewordsGroup1: 107, blocksGroup2: 5, dataCodewordsGroup2: 108 },
];

const ALIGNMENT_CENTERS: number[][] = [
  [],
  [],
  [6, 18],
  [6, 22],
  [6, 26],
  [6, 30],
  [6, 34],
  [6, 22, 38],
  [6, 24, 42],
  [6, 26, 46],
  [6, 28, 50],
  [6, 30, 54],
  [6, 32, 58],
  [6, 34, 62],
  [6, 26, 46, 66],
  [6, 26, 48, 70],
  [6, 26, 50, 74],
  [6, 30, 54, 78],
  [6, 30, 56, 82],
  [6, 30, 58, 86],
  [6, 34, 62, 90],
];

const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) {
      x ^= 0x11d;
    }
  }
  for (let i = 255; i < 512; i++) {
    GF_EXP[i] = GF_EXP[i - 255];
  }
})();

function gfMul(a: number, b: number): number {
  if (a === 0 || b === 0) return 0;
  return GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function rsGeneratorPoly(degree: number): Uint8Array {
  let poly = new Uint8Array([1]);
  for (let i = 0; i < degree; i++) {
    const next = new Uint8Array(poly.length + 1);
    const factor = GF_EXP[i];
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= gfMul(poly[j], factor);
    }
    poly = next;
  }
  return poly;
}

function rsComputeEcc(data: Uint8Array, ecCount: number): Uint8Array {
  const gen = rsGeneratorPoly(ecCount);
  const rem = new Uint8Array(ecCount);
  for (let i = 0; i < data.length; i++) {
    const factor = data[i] ^ rem[0];
    rem.copyWithin(0, 1);
    rem[ecCount - 1] = 0;
    if (factor !== 0) {
      for (let j = 0; j < ecCount; j++) {
        rem[j] ^= gfMul(gen[j + 1], factor);
      }
    }
  }
  return rem;
}

function selectVersion(byteLen: number): QrVersionParams {
  for (const params of QR_VERSION_TABLE_L) {
    const totalData =
      params.blocksGroup1 * params.dataCodewordsGroup1 + params.blocksGroup2 * params.dataCodewordsGroup2;
    const countBits = params.version <= 9 ? 8 : 16;
    const overheadBits = 4 + countBits;
    const capacityBytes = Math.floor((totalData * 8 - overheadBits) / 8);
    if (byteLen <= capacityBytes) {
      return params;
    }
  }
  throw new Error('QR payload exceeds maximum supported capacity');
}

function encodeDataCodewords(bytes: Uint8Array, params: QrVersionParams): Uint8Array {
  const totalData =
    params.blocksGroup1 * params.dataCodewordsGroup1 + params.blocksGroup2 * params.dataCodewordsGroup2;
  const bits: number[] = [];
  const pushBits = (val: number, len: number) => {
    for (let i = len - 1; i >= 0; i--) {
      bits.push((val >>> i) & 1);
    }
  };

  pushBits(0b0100, 4);
  pushBits(bytes.length, params.version <= 9 ? 8 : 16);
  for (let i = 0; i < bytes.length; i++) {
    pushBits(bytes[i], 8);
  }

  const maxBits = totalData * 8;
  const termLen = Math.min(4, maxBits - bits.length);
  pushBits(0, termLen);
  while (bits.length % 8 !== 0) {
    bits.push(0);
  }

  const out = new Uint8Array(totalData);
  let byteIdx = 0;
  for (let i = 0; i < bits.length; i += 8) {
    let b = 0;
    for (let j = 0; j < 8; j++) {
      b = (b << 1) | bits[i + j];
    }
    out[byteIdx++] = b;
  }

  const padBytes = [0xec, 0x11];
  let padIdx = 0;
  while (byteIdx < totalData) {
    out[byteIdx++] = padBytes[padIdx & 1];
    padIdx++;
  }
  return out;
}

function interleaveBlocks(data: Uint8Array, params: QrVersionParams): Uint8Array {
  const dataBlocks: Uint8Array[] = [];
  const ecBlocks: Uint8Array[] = [];
  let offset = 0;

  for (let i = 0; i < params.blocksGroup1; i++) {
    const block = data.slice(offset, offset + params.dataCodewordsGroup1);
    offset += params.dataCodewordsGroup1;
    dataBlocks.push(block);
    ecBlocks.push(rsComputeEcc(block, params.ecCodewordsPerBlock));
  }
  for (let i = 0; i < params.blocksGroup2; i++) {
    const block = data.slice(offset, offset + params.dataCodewordsGroup2);
    offset += params.dataCodewordsGroup2;
    dataBlocks.push(block);
    ecBlocks.push(rsComputeEcc(block, params.ecCodewordsPerBlock));
  }

  const result = new Uint8Array(params.totalCodewords);
  let outIdx = 0;
  const maxDataLen = Math.max(params.dataCodewordsGroup1, params.dataCodewordsGroup2);
  for (let i = 0; i < maxDataLen; i++) {
    for (const blk of dataBlocks) {
      if (i < blk.length) {
        result[outIdx++] = blk[i];
      }
    }
  }
  for (let i = 0; i < params.ecCodewordsPerBlock; i++) {
    for (const ec of ecBlocks) {
      result[outIdx++] = ec[i];
    }
  }
  return result;
}

function computeFormatBits(mask: number): number {
  const data = (0b01 << 3) | (mask & 0b111);
  let rem = data << 10;
  for (let i = 14; i >= 10; i--) {
    if ((rem >>> i) & 1) {
      rem ^= 0x537 << (i - 10);
    }
  }
  return ((data << 10) | rem) ^ 0x5412;
}

function computeVersionBits(version: number): number {
  let rem = version << 12;
  for (let i = 17; i >= 12; i--) {
    if ((rem >>> i) & 1) {
      rem ^= 0x1f25 << (i - 12);
    }
  }
  return (version << 12) | rem;
}

function applyMaskBit(mask: number, r: number, c: number): boolean {
  switch (mask) {
    case 0:
      return (r + c) % 2 === 0;
    case 1:
      return r % 2 === 0;
    case 2:
      return c % 3 === 0;
    case 3:
      return (r + c) % 3 === 0;
    case 4:
      return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
    case 5:
      return ((r * c) % 2) + ((r * c) % 3) === 0;
    case 6:
      return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
    default:
      return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
  }
}

function drawFormatBits(modules: boolean[][], size: number, mask: number) {
  const bits = computeFormatBits(mask);
  for (let i = 0; i <= 5; i++) modules[8][i] = ((bits >>> (14 - i)) & 1) === 1;
  modules[8][7] = ((bits >>> 8) & 1) === 1;
  modules[8][8] = ((bits >>> 7) & 1) === 1;
  modules[7][8] = ((bits >>> 6) & 1) === 1;
  for (let i = 9; i < 15; i++) modules[14 - i][8] = ((bits >>> (14 - i)) & 1) === 1;

  for (let i = 0; i < 8; i++) modules[8][size - 1 - i] = ((bits >>> i) & 1) === 1;
  for (let i = 8; i < 15; i++) modules[size - 15 + i][8] = ((bits >>> i) & 1) === 1;
  modules[size - 8][8] = true;
}

function drawVersionBits(modules: boolean[][], isFunc: boolean[][], size: number, version: number) {
  if (version < 7) return;
  const bits = computeVersionBits(version);
  for (let i = 0; i < 18; i++) {
    const bit = ((bits >>> i) & 1) === 1;
    const a = size - 11 + (i % 3);
    const b = Math.floor(i / 3);
    modules[a][b] = bit;
    isFunc[a][b] = true;
    modules[b][a] = bit;
    isFunc[b][a] = true;
  }
}

function scorePenalty(modules: boolean[][], size: number): number {
  let score = 0;
  for (let r = 0; r < size; r++) {
    let runColor = modules[r][0];
    let runLen = 1;
    for (let c = 1; c < size; c++) {
      if (modules[r][c] === runColor) {
        runLen++;
      } else {
        if (runLen >= 5) score += 3 + (runLen - 5);
        runColor = modules[r][c];
        runLen = 1;
      }
    }
    if (runLen >= 5) score += 3 + (runLen - 5);
  }
  for (let c = 0; c < size; c++) {
    let runColor = modules[0][c];
    let runLen = 1;
    for (let r = 1; r < size; r++) {
      if (modules[r][c] === runColor) {
        runLen++;
      } else {
        if (runLen >= 5) score += 3 + (runLen - 5);
        runColor = modules[r][c];
        runLen = 1;
      }
    }
    if (runLen >= 5) score += 3 + (runLen - 5);
  }
  for (let r = 0; r < size - 1; r++) {
    for (let c = 0; c < size - 1; c++) {
      const color = modules[r][c];
      if (color === modules[r][c + 1] && color === modules[r + 1][c] && color === modules[r + 1][c + 1]) {
        score += 3;
      }
    }
  }
  let dark = 0;
  for (let r = 0; r < size; r++) {
    for (let c = 0; c < size; c++) {
      if (modules[r][c]) dark++;
    }
  }
  const total = size * size;
  const k = Math.floor(Math.abs(dark * 20 - total * 10) / total);
  score += k * 10;
  return score;
}

export interface EncodedQrMatrix {
  version: number;
  size: number;
  modules: boolean[][];
}

export function encodeQrMatrix(text: string): EncodedQrMatrix {
  const bytes = new TextEncoder().encode(text);
  const params = selectVersion(bytes.length);
  const size = params.version * 4 + 17;

  const baseModules: boolean[][] = Array.from({ length: size }, () => Array<boolean>(size).fill(false));
  const isFunc: boolean[][] = Array.from({ length: size }, () => Array<boolean>(size).fill(false));

  const setFunc = (r: number, c: number, dark: boolean) => {
    if (r >= 0 && r < size && c >= 0 && c < size) {
      baseModules[r][c] = dark;
      isFunc[r][c] = true;
    }
  };

  const drawFinder = (r0: number, c0: number) => {
    for (let dr = -1; dr <= 7; dr++) {
      for (let dc = -1; dc <= 7; dc++) {
        const r = r0 + dr;
        const c = c0 + dc;
        if (r < 0 || r >= size || c < 0 || c >= size) continue;
        const inOuter = dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6;
        const dark =
          inOuter &&
          (dr === 0 || dr === 6 || dc === 0 || dc === 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4));
        setFunc(r, c, dark);
      }
    }
  };

  drawFinder(0, 0);
  drawFinder(0, size - 7);
  drawFinder(size - 7, 0);

  for (let i = 8; i < size - 8; i++) {
    setFunc(6, i, i % 2 === 0);
    setFunc(i, 6, i % 2 === 0);
  }

  const centers = ALIGNMENT_CENTERS[params.version] || [];
  for (let i = 0; i < centers.length; i++) {
    for (let j = 0; j < centers.length; j++) {
      if ((i === 0 && j === 0) || (i === 0 && j === centers.length - 1) || (i === centers.length - 1 && j === 0)) {
        continue;
      }
      const cr = centers[i];
      const cc = centers[j];
      for (let dr = -2; dr <= 2; dr++) {
        for (let dc = -2; dc <= 2; dc++) {
          const dist = Math.max(Math.abs(dr), Math.abs(dc));
          setFunc(cr + dr, cc + dc, dist !== 1);
        }
      }
    }
  }

  for (let i = 0; i < 9; i++) {
    if (!isFunc[8][i]) isFunc[8][i] = true;
    if (!isFunc[i][8]) isFunc[i][8] = true;
  }
  for (let i = 0; i < 8; i++) {
    isFunc[8][size - 1 - i] = true;
    isFunc[size - 1 - i][8] = true;
  }
  setFunc(size - 8, 8, true);
  drawVersionBits(baseModules, isFunc, size, params.version);

  const dataCw = encodeDataCodewords(bytes, params);
  const allCw = interleaveBlocks(dataCw, params);

  let bitIdx = 0;
  const totalBits = allCw.length * 8;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let vert = 0; vert < size; vert++) {
      const upward = ((right + 1) & 2) === 0;
      const r = upward ? size - 1 - vert : vert;
      for (let j = 0; j < 2; j++) {
        const c = right - j;
        if (isFunc[r][c]) continue;
        let dark = false;
        if (bitIdx < totalBits) {
          dark = ((allCw[bitIdx >>> 3] >>> (7 - (bitIdx & 7))) & 1) === 1;
          bitIdx++;
        }
        baseModules[r][c] = dark;
      }
    }
  }

  let bestMask = 0;
  let bestScore = Number.MAX_SAFE_INTEGER;
  let bestModules = baseModules;

  for (let mask = 0; mask < 8; mask++) {
    const candidate = baseModules.map((row, r) =>
      row.map((val, c) => (isFunc[r][c] ? val : applyMaskBit(mask, r, c) ? !val : val)),
    );
    drawFormatBits(candidate, size, mask);
    const penalty = scorePenalty(candidate, size);
    if (penalty < bestScore) {
      bestScore = penalty;
      bestMask = mask;
      bestModules = candidate;
    }
  }
  void bestMask;

  return {
    version: params.version,
    size,
    modules: bestModules,
  };
}
