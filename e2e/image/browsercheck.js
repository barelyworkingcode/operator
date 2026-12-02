const pw = require(process.env.PW_CORE || "/opt/pw");
(async () => {
  const t = Date.now();
  const b = await pw.webkit.launch();
  console.log("launch", ((Date.now() - t) / 1000).toFixed(1) + "s");
  const p = await b.newPage();
  await p.setContent("<title>ok</title>");
  console.log(await p.title());
  console.log(await p.evaluate(() => navigator.userAgent));
  if (process.env.HOLD) await new Promise((r) => setTimeout(r, +process.env.HOLD));
  await b.close();
})().catch((e) => { console.error(e); process.exit(1); });
