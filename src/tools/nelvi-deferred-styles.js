// Runs as a same-origin external script. No inline handler, dynamic code,
// HTML manipulation or extra stylesheet download is required. Angular has
// already rendered Critical CSS and requested the deferred stylesheet.
// `defer` ensures the generated <link> nodes exist before this runs.
for (const link of document.querySelectorAll('link[data-nelvi-deferred-style]')) {
  if (link.rel === 'stylesheet' && link.media === 'print') {
    link.media = 'all';
  }
}
