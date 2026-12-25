#!/usr/bin/env node
// Regenerates internal/strategybot/testdata fixtures deterministically:
//   - ohlcv_btcusdt_1h.json   synthetic OHLCV dataset
//   - sma_cross_expected.json expected intent sequence (JS reference mirror)
//   - sma_cross.wasm, oom.wasm, probe.wasm prebuilt fixtures (no node needed at test time)
//
// Usage: npm run build:fixtures   (from tools/strategy-compiler)

import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import process from "node:process";
import { fileURLToPath } from "node:url";
import { compile, COMPILER_VERSION } from "./compile.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const testdataDir = path.resolve(here, "..", "..", "internal", "strategybot", "testdata");

const SYMBOL = "BTCUSDT";
const TIMEFRAME = "1h";
const START_TS = 1700000000000;
const STEP_MS = 3600 * 1000;
const BARS = 180;
const FAST = 20;
const SLOW = 50;

function round4(x) {
  return Number(x.toFixed(4));
}

function generateCandles() {
  const candles = [];
  for (let i = 0; i < BARS; i++) {
    const close = round4(100 + 8 * Math.sin(i / 5) + 0.02 * i);
    const open = i === 0 ? 100 : candles[i - 1].c;
    const high = round4(Math.max(open, close) + 0.25 + (i % 3) * 0.05);
    const low = round4(Math.min(open, close) - 0.25 - (i % 4) * 0.05);
    const v = round4(10 + (i % 7) + (i % 5) * 0.5);
    candles.push({ ts: START_TS + i * STEP_MS, o: open, h: high, l: low, c: close, v });
  }
  return candles;
}

function expectedIntents(candles) {
  let prevFast = 0;
  let prevSlow = 0;
  let hasPrev = false;
  let seq = 0;
  const out = [];
  for (let t = 0; t < candles.length; t++) {
    if (t + 1 < SLOW) continue;
    let sumFast = 0;
    let sumSlow = 0;
    for (let i = t - SLOW + 1; i <= t; i++) {
      sumSlow += candles[i].c;
      if (i >= t - FAST + 1) sumFast += candles[i].c;
    }
    const fast = sumFast / FAST;
    const slow = sumSlow / SLOW;
    if (hasPrev) {
      let side = null;
      if (prevFast <= prevSlow && fast > slow) side = "buy";
      else if (prevFast >= prevSlow && fast < slow) side = "sell";
      if (side) {
        seq++;
        out.push({
          bar_index: t,
          ts: candles[t].ts,
          intent: {
            type: "market",
            side,
            symbol: SYMBOL,
            quantity: 0.1,
            limit_price: 0,
            client_ref: `s-${seq}`,
          },
        });
      }
    }
    prevFast = fast;
    prevSlow = slow;
    hasPrev = true;
  }
  return out;
}

function rsiArray(closes, period = 14) {
  const out = new Array(closes.length).fill(0);
  if (period <= 0 || closes.length <= period) return out;
  let avgGain = 0;
  let avgLoss = 0;
  for (let i = 1; i <= period; i++) {
    const change = closes[i] - closes[i - 1];
    if (change > 0) avgGain += change;
    else if (change < 0) avgLoss += -change;
  }
  avgGain /= period;
  avgLoss /= period;
  const value = (g, l) => {
    if (l === 0) return g === 0 ? 50 : 100;
    return 100 - 100 / (1 + g / l);
  };
  out[period] = value(avgGain, avgLoss);
  for (let i = period + 1; i < closes.length; i++) {
    const change = closes[i] - closes[i - 1];
    const gain = change > 0 ? change : 0;
    const loss = change < 0 ? -change : 0;
    avgGain = (avgGain * (period - 1) + gain) / period;
    avgLoss = (avgLoss * (period - 1) + loss) / period;
    out[i] = value(avgGain, avgLoss);
  }
  return out;
}

function makeIntent(side, seq) {
  return {
    type: "market",
    side,
    symbol: SYMBOL,
    quantity: 0.1,
    limit_price: 0,
    client_ref: `s-${seq}`,
  };
}

function expectedRsiIntents(candles) {
  const rsi = rsiArray(candles.map((c) => c.c), 14);
  let lastSignal = 0;
  let seq = 0;
  const out = [];
  for (let t = 0; t < candles.length; t++) {
    if (t + 1 < 15) continue;
    const r = rsi[t];
    if (r < 30) {
      if (lastSignal !== 1) {
        seq++;
        out.push({ bar_index: t, ts: candles[t].ts, intent: makeIntent("buy", seq) });
        lastSignal = 1;
      }
    } else if (r > 70) {
      if (lastSignal !== -1) {
        seq++;
        out.push({ bar_index: t, ts: candles[t].ts, intent: makeIntent("sell", seq) });
        lastSignal = -1;
      }
    }
  }
  return out;
}

function expectedBreakoutIntents(candles) {
  let lastSignal = 0;
  let seq = 0;
  const out = [];
  for (let t = 0; t < candles.length; t++) {
    if (t < 1) continue;
    const close = candles[t].c;
    const prevHigh = candles[t - 1].h;
    const prevLow = candles[t - 1].l;
    if (close > prevHigh) {
      if (lastSignal !== 1) {
        seq++;
        out.push({ bar_index: t, ts: candles[t].ts, intent: makeIntent("buy", seq) });
        lastSignal = 1;
      }
    } else if (close < prevLow) {
      if (lastSignal !== -1) {
        seq++;
        out.push({ bar_index: t, ts: candles[t].ts, intent: makeIntent("sell", seq) });
        lastSignal = -1;
      }
    }
  }
  return out;
}

async function main() {
  mkdirSync(testdataDir, { recursive: true });
  const candles = generateCandles();
  const dataset = { symbol: SYMBOL, timeframe: TIMEFRAME, candles };
  writeFileSync(path.join(testdataDir, "ohlcv_btcusdt_1h.json"), `${JSON.stringify(dataset, null, 2)}\n`);

  const intents = expectedIntents(candles);
  if (intents.length === 0) {
    throw new Error("synthetic dataset produced no SMA crosses; adjust generator");
  }
  const expected = {
    strategy: "sma_cross.asc",
    dataset: "ohlcv_btcusdt_1h.json",
    params: { qty: 0.1 },
    compiler_version: COMPILER_VERSION,
    intents,
  };
  writeFileSync(path.join(testdataDir, "sma_cross_expected.json"), `${JSON.stringify(expected, null, 2)}\n`);

  for (const [name, strategy, builder] of [
    ["rsi_meanrev_expected.json", "rsi_meanrev.asc", expectedRsiIntents],
    ["breakout_expected.json", "breakout.asc", expectedBreakoutIntents],
  ]) {
    const seq = builder(candles);
    if (seq.length === 0) {
      throw new Error(`synthetic dataset produced no intents for ${strategy}`);
    }
    const fixture = {
      strategy,
      dataset: "ohlcv_btcusdt_1h.json",
      params: {},
      compiler_version: COMPILER_VERSION,
      intents: seq,
    };
    writeFileSync(path.join(testdataDir, name), `${JSON.stringify(fixture, null, 2)}\n`);
    process.stdout.write(`${strategy} expected intents: ${seq.length}\n`);
  }

  for (const name of [
    "sma_cross",
    "oom",
    "probe",
    "spin",
    "indicator_ref",
    "rsi_meanrev",
    "breakout",
    "tick_emit",
    "mtf_probe",
    "p2_probe",
    "cancel_probe",
    "ack_probe",
  ]) {
    const src = path.join(testdataDir, `${name}.asc`);
    const out = path.join(testdataDir, `${name}.wasm`);
    await compile(src, out, { stdout: process.stdout, stderr: process.stderr });
    process.stdout.write(`built ${path.relative(process.cwd(), out)} (${COMPILER_VERSION})\n`);
  }
  process.stdout.write(`sma_cross expected intents: ${intents.length}\n`);
}

await main();
