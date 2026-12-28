// Runs before the page is drawn, so a light choice does not flash dark.
"use strict";
try { if (localStorage.getItem("theme") === "light") document.documentElement.dataset.theme = "light"; } catch {}
try { if (localStorage.getItem("night") === "still") document.documentElement.dataset.night = "still"; } catch {}
