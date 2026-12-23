// Shared Nelvi Lab / Workspace adapter: request physical framebuffer pixels,
// not CSS pixels. Fit the existing bounded display contract uniformly when
// the screen exceeds the supported geometry; do not distort its aspect ratio.
export function nativeDisplaySize(width, height, dpr = 1) {
    if (![width, height, dpr].every(Number.isFinite) || width <= 0 || height <= 0 || dpr <= 0) return null;
    const scale = Math.min(dpr, 3840 / width, 2160 / height);
    return {width: Math.min(3840, Math.max(320, Math.round(width * scale))),
            height: Math.min(2160, Math.max(240, Math.round(height * scale)))};
}

// A zoom or move between monitors can change DPR without changing CSS size.
export function observePixelRatio(onChange) {
    let query;
    const update = () => {
        query?.removeEventListener('change', update);
        query = window.matchMedia(`(resolution: ${window.devicePixelRatio || 1}dppx)`);
        query.addEventListener('change', update);
        onChange();
    };
    update();
    return () => query?.removeEventListener('change', update);
}
