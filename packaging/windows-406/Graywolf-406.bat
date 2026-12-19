@echo off
title Graywolf + dec406 - fermer cette fenetre pour arreter
cd /d "%~dp0"
set DATA=%LOCALAPPDATA%\graywolf-406
if not exist "%DATA%" mkdir "%DATA%"
echo Graywolf demarre. La page s'ouvre dans le navigateur : http://127.0.0.1:8080
echo Fermer cette fenetre (ou Ctrl-C) arrete Graywolf et le decodeur.
echo.
start "" /min cmd /c "ping -n 7 127.0.0.1 >nul & start http://127.0.0.1:8080/"
graywolf.exe -config "%DATA%\graywolf.db" -history-db "%DATA%\graywolf-history.db" -tile-cache-dir "%DATA%\tiles" -modem "%~dp0graywolf-modem.exe" -http 127.0.0.1:8080
echo.
echo Graywolf s'est arrete. Si c'est inattendu, le message est ci-dessus.
pause
