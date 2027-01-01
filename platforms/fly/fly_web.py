"""Install the Fly-only activity endpoint inside OpenChamber's UI auth boundary."""
import os
from pathlib import Path
import sys


def install(root, seconds):
    routes = root / 'build/server/bundle.js'
    index = root / 'dist/index.html'
    anchor = 'registerStaticRoutes:app=>{'
    code = routes.read_text()
    html = index.read_text()
    if (code.count(anchor) != 1 or html.count('</head>') != 1 or
            'isRequestAuthorized:isRequestAuthorized2' not in code or 'fs140.existsSync(distPath)' not in code):
        raise RuntimeError('Review Fly integration against updated OpenChamber')
    if "'/fly-activity'" not in code:
        routes.write_text(code.replace(anchor, anchor + """
        app.post('/fly-activity', async (req, res) => {
            res.set('Cache-Control', 'no-store');
            if (req.get('X-Fly-Activity') !== '1' ||
                (req.get('Sec-Fetch-Site') && req.get('Sec-Fetch-Site') !== 'same-origin') ||
                !await isRequestAuthorized2(req, res).catch(() => false)) return res.sendStatus(403);
            if (!req.query.notice) await fs140.promises.writeFile('/run/fly-activity', '');
            const notice = await fs140.promises.readFile('/workspace/.fly-idle.json', 'utf8')
                .then(JSON.parse).catch(() => null);
            res.json({state: notice?.state, at: notice?.at, sent: notice?.sent});
        });
"""))
    if '/fly-idle.js' not in html:
        index.write_text(html.replace('</head>', '<script defer src="/fly-idle.js"></script></head>'))
    source = Path(__file__).with_name('fly-idle.js').read_text()
    (index.parent / 'fly-idle.js').write_text(source.replace('IDLE_MS', str(seconds * 1000)))
    (index.parent / 'fly-idle.html').write_text(
        '<!doctype html><meta charset="UTF-8"><meta name="viewport" content="width=device-width">'
        '<title>开发机连接已暂停</title><body style="font:18px system-ui;text-align:center;padding:12vh 1rem">'
        '<h2>开发机连接已暂停</h2><p>后台任务可能仍在运行。点击恢复连接，必要时会自动开机。</p>'
        '<button style="padding:12px 24px;font:inherit">恢复连接</button>'
        '<script src="/fly-idle.js"></script></body>')


if __name__ == '__main__':
    install(Path(sys.argv[1]), int(os.environ['FLY_IDLE_SECONDS']))
