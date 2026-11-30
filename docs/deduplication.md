# Exakte Duplikate finden und in den Papierkorb verschieben

Stand: Implementierung im Repository; noch nicht auf Render bereitgestellt oder mit echten pCloud-Dateien abgenommen.

pCloud verhindert laut [Hilfe](https://help.pcloud.com/article/uploading-downloading-organizing) bei der Desktop-Funktion „Uploads“ einen Upload, wenn im Zielordner bereits eine Datei mit gleichem Namen und Inhalt liegt. Eine automatische Bereinigung schon vorhandener Kopien in verschiedenen Ordnern ist damit nicht beschrieben.

## Ablauf

1. `PCLOUD_ENABLE_DEDUP_SCAN=true` schaltet das lesende Tool `find_exact_duplicates` frei. Ohne Option bleibt der bisherige Tool-Katalog unverändert.
2. `find_exact_duplicates({"folder_id":0})` prüft den erlaubten Teilbaum. Standardmäßig berücksichtigt es Bilder und Videos; `include_all_files:true` erweitert den Suchbereich auf alle Dateitypen. Fremde und geteilte Dateien werden übersprungen.
3. Gleiche Größe und pCloud-Inhaltshash bilden nur Kandidaten. Jede ausgegebene Gruppe wird zusätzlich über die pCloud-Methode `checksumfile` mit SHA-256 abgeglichen. Eine Gruppe enthält eine zu behaltende Datei und weitere bytegleiche Kopien. Standardregel: ältester Erstellungszeitpunkt, bei Gleichstand kleinste Datei-ID.
4. Erst `PCLOUD_ENABLE_DEDUP_DELETE=true` registriert `delete_exact_duplicate`. Das setzt einen MCP-Zugang mit `files:write` voraus. Der Aufruf benennt `keep_file_id`, `delete_file_id` und `expected_sha256` aus dem Scan. Vor dem pCloud-Aufruf prüft der Server Besitzer, erlaubten Ordnerbaum, Dateiversion und SHA-256 beider Dateien erneut. Der Löschaufruf betrifft ausschließlich die bezeichnete Kopie und verschiebt sie in den [pCloud-Papierkorb](https://docs.pcloud.com/methods/trash/).

Die zwei Tools sind getrennt freizuschalten. `PCLOUD_ENABLE_WRITES` bleibt im nativen Render-Dienst gesperrt; die Duplikatlöschung aktiviert weder Upload noch allgemeines Löschen. Die bestehende Leseversion wird durch das Hinzufügen des Codes nicht automatisch geändert.

## Grenzen

- Ein Scan prüft höchstens 20 Ordner, 2000 Dateien und 20 Kandidaten-Checksums. `truncated:true` bedeutet, dass weitere Teilbäume separat geprüft werden müssen. Es gibt keine automatische Hintergrundaufgabe.
- pCloud bietet bei `deletefile` keine bedingte Löschung anhand einer Dateiversion. Zwischen letzter Prüfung und Löschung bleibt ein kleines Rennen mit anderen pCloud-Clients. Bei unklarem Ergebnis im Papierkorb und im Ordner nachsehen; nicht automatisch erneut löschen.
- Ein SHA-256-Gleichstand gilt als hinreichender Identitätsnachweis für diese Funktion, ersetzt aber keinen vollständigen Bytevergleich bei einem speziellen forensischen Anspruch.
- Die Löschung entfernt nur die gewählte Datei aus der aktiven Ordneransicht. Der Papierkorb wird nicht geleert. Die Wiederherstellung ist über pCloud möglich, solange die Datei dort liegt.
- Geteilte Dateien sind ausgenommen. Gleiche Inhalte mit verschiedenen Formaten oder neu kodierten Videos gelten nicht als exakt identisch.
