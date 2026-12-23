/*
 * Copyright 2025-2026 Nuvolaris Inc
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */


// Sizing of the Responsive device preview (spec/3-app.md "Device Preview").
// A size is { w, h, device }: CSS pixels, and the id of the device it was
// picked from, '' for a custom size. No DOM here: app.html does the wiring.
const DevicePreview = (() => {
    const MIN = 200;
    const MAX = 4000;
    const DEVICES = [
        { id: 'iphone-se', label: 'iPhone SE', w: 375, h: 667 },
        { id: 'iphone-pro-max', label: 'iPhone Pro Max', w: 440, h: 956 },
        { id: 'pixel', label: 'Pixel', w: 412, h: 915 },
        { id: 'galaxy', label: 'Galaxy', w: 360, h: 780 },
        { id: 'ipad-mini', label: 'iPad Mini', w: 744, h: 1133 },
        { id: 'ipad-pro', label: 'iPad Pro', w: 1024, h: 1366 },
        { id: 'laptop', label: 'Laptop', w: 1440, h: 900 }
    ];

    const initial = () => ({ w: 640, h: 800, device: '' });
    const clamp = (n) => Math.min(MAX, Math.max(MIN, Math.round(n)));

    // A typed value: clamped, or the fallback when it is not a number.
    function dimension(value, fallback) {
        const n = String(value).trim() === '' ? NaN : Number(value);
        return Number.isFinite(n) ? clamp(n) : fallback;
    }

    // An unknown id ("Responsive") keeps the size and drops the device.
    function pick(size, id) {
        const d = DEVICES.find((x) => x.id === id);
        return d ? { w: d.w, h: d.h, device: d.id } : { w: size.w, h: size.h, device: '' };
    }

    const rotate = (size) => ({ w: size.h, h: size.w, device: size.device });

    // The stored size, or the initial one. The device is kept only while its
    // size, in either orientation, is still the stored one.
    function parse(text) {
        let s = null;
        try { s = JSON.parse(text); } catch (_) { /* not ours */ }
        if (!s || !Number.isFinite(s.w) || !Number.isFinite(s.h)) return initial();
        const w = clamp(s.w);
        const h = clamp(s.h);
        const d = DEVICES.find((x) => x.id === s.device);
        const same = !!d && ((d.w === w && d.h === h) || (d.w === h && d.h === w));
        return { w, h, device: same ? d.id : '' };
    }

    // Scale that fits w x h in the box: never enlarged, never zero.
    const fit = (w, h, boxW, boxH) => Math.max(0.05, Math.min(1, boxW / w, boxH / h));

    // Size after dragging a handle ('x', 'y' or 'xy') by dx, dy screen pixels.
    // The frame is centered, so an edge moves by half of what the size grows.
    function drag(start, axis, dx, dy, scale) {
        return {
            w: axis.includes('x') ? clamp(start.w + 2 * dx / scale) : start.w,
            h: axis.includes('y') ? clamp(start.h + 2 * dy / scale) : start.h,
            device: ''
        };
    }

    return { MIN, MAX, DEVICES, dimension, pick, rotate, parse, fit, drag };
})();
