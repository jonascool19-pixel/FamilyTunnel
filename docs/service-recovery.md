# Dienste pausieren und Verbindungen wiederherstellen

Unter „Gespeicherte Dienste“ bleiben eingerichtete Webdienste und direkte
Portfreigaben auch nach „Deaktivieren“ sichtbar. „Aktivieren“ verwendet dieselbe
Konfiguration, dieselbe ID und denselben öffentlichen Port. Nur „Löschen“ entfernt
die Freigabe ausdrücklich.

Die Heimnetzsuche und „Suchergebnisse zurücksetzen“ entfernen ausschließlich
neue, ungespeicherte Suchvorschläge. Bereits gespeicherte Freigaben bleiben auch
deaktiviert erhalten. Beim Update werden ältere Einträge vorsorglich als
gespeichert behandelt, weil ältere Datenbanken pausierte Dienste und reine
Suchvorschläge nicht unterscheiden können. Überflüssige ältere Vorschläge lassen
sich einzeln löschen.

## Vorübergehende Unterbrechung

Ist das Heim-Backend vorübergehend nicht erreichbar, kann der öffentliche Zugriff
HTTP 502 liefern. Sobald derselbe Dienst mit demselben Zertifikat wieder antwortet,
verbindet sich der Proxy bei einer neuen Anfrage wieder. Dafür ist keine erneute
Einrichtung nötig. FamilyTunnel startet den eigentlichen Heimdienst nicht neu.

## Geändertes lokales HTTPS-Zertifikat

FamilyTunnel bindet ausgewählte private HTTPS-Backends an den SHA-256-Fingerabdruck
ihres vollständigen Zertifikats. Ein erneuertes oder ausgetauschtes Zertifikat hat
einen anderen Fingerabdruck. Der gespeicherte Dienst bleibt bestehen; FamilyTunnel
verweigert die TLS-Verbindung bis zur Bestätigung.

1. Beim betroffenen Dienst „Zertifikat prüfen“ wählen.
2. Den neuen Fingerabdruck mit dem Zertifikat auf dem eigenen Heimserver vergleichen.
   Die Oberfläche zeigt den alten und neuen Fingerabdruck sowie Inhaber, Aussteller
   und Gültigkeitszeitraum.
3. Das neue Zertifikat ausdrücklich bestätigen. Abbrechen verändert keine Bindung.
4. FamilyTunnel prüft das bestätigte Zertifikat erneut am gespeicherten Ziel und
   mit dem gespeicherten TLS-Servernamen. Ändert sich das Zertifikat erneut oder
   wird die Route währenddessen bearbeitet, muss die Prüfung wiederholt werden.

Die Bestätigung verändert nur die Zertifikatbindung. Name, Ziel, öffentlicher Port
und Aktivierungszustand bleiben erhalten. Ein pausierter Dienst wird dadurch
nicht aktiviert. Der Vorgang wird im Ereignisprotokoll festgehalten.

## Kurze Zertifikatslaufzeiten und automatische Erneuerung

Für einen Heimdienst mit eigener Zertifizierungsstelle kann der Client in seiner
gesicherten `config.json` eine lokale CA pro HTTPS-Ziel verwenden. Dafür das
**öffentliche Stammzertifikat** direkt vom verwalteten Aussteller beziehen und
dessen SHA-256-Fingerabdruck über einen unabhängigen, vertrauenswürdigen Zugang
prüfen. Private Schlüssel gehören nicht in die FamilyTunnel-Konfiguration.

Die optionale Liste `backend_tls_authorities` enthält je HTTPS-Ziel ein Objekt
mit `backend` (gespeicherte HTTPS-Adresse einschließlich Port),
`server_name` (der in der Route gespeicherte TLS-Name) und `root_pem` (das
öffentliche Stammzertifikat im PEM-Format als JSON-Zeichenkette). Das Ziel und der
TLS-Name müssen exakt mit der gespeicherten Route übereinstimmen. Nach dem Laden
der Konfiguration validiert FamilyTunnel für diese Verbindung die Kette bis
zur angegebenen CA, den Namen, die Gültigkeit und den TLS-Verwendungszweck.
Erneuerten Dienstzertifikaten derselben CA wird dadurch automatisch vertraut.
Bei einem Wechsel der CA selbst muss die neue CA separat geprüft und eingerichtet
werden. Weitere Dienste behalten ihre jeweilige Zertifikatsprüfung.

Die Einstellung wird ausschließlich im Heim-Client ausgewertet. Für die
Rückkehr zur bisherigen Bindung den zugehörigen Eintrag aus der Liste entfernen.

## Aktualisieren und prüfen

Den bestehenden Updateablauf verwenden: zuerst den Oracle-Server, danach den
Heim-Client aktualisieren. Die neue Kennzeichnung gespeicherter Portfreigaben wird
auch zwischen den beiden Controllern synchronisiert. Die Datenbankmigration
erhält vorhandene Einträge und ist wiederholt ausführbar.

Der bestehende GitHub-Actions-Ablauf erzeugt weiterhin geprüfte Linux-Pakete für
amd64 und arm64. Diese Änderung richtet keine automatische Veröffentlichung und
keine Installation oder Neustarts auf produktiven Systemen ein.

Die Regressionstests prüfen die Wiederverbindung nach einem echten lokalen
TLS-Listener-Neustart, die explizite Zertifikatsbestätigung, abgelehnte falsche und
veraltete Bestätigungen sowie Pausieren, Suchbereinigung, Datenbank-Neuöffnung und
Reaktivieren. Alle Testziele sind isoliert; es werden keine Produktivsysteme
kontaktiert oder neu gestartet.
