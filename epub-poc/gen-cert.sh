#!/bin/sh
cd /home/johnny/code/cloudsbit/dsh-patent-writing/epub-poc
openssl req -x509 -newkey rsa:2048 -nodes -keyout key.pem -out cert.pem -days 30 -subj "/CN=epub.cnipa.gov.cn" 2>&1 | tail -1
ls -la *.pem
ls /root/.cache/ms-playwright/chromium-1255/chrome-linux64/ | head -5