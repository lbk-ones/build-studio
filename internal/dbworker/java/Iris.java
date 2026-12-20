import java.io.IOException;
import java.io.OutputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.sql.Driver;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.util.Locale;
import java.util.Properties;

final class Iris {
    private Iris() {}

    // local.json version names are administrator-defined labels. Check the
    // loaded driver before connecting, since older releases silently ignore
    // serverHostNameVerification even when the profile explicitly requests it.
    static void requireSecureDriver(Driver driver) throws SQLException {
        if (!driver.getClass().getName().equals("com.intersystems.jdbc.IRISDriver")
                || driver.getMajorVersion() != 3 || driver.getMinorVersion() != 11) {
            throw new SQLFeatureNotSupportedException("IRIS TLS 需要已验证主机名校验的官方 3.11.x JDBC 驱动");
        }
    }

    // IRIS enables encryption with /:::true but its own TLS profile defaults
    // to not checking the hostname. Supply an isolated profile for this JVM.
    static void configureTLS() throws IOException {
        Properties settings = new Properties();
        settings.setProperty("protocol", "TLS");
        settings.setProperty("serverHostNameVerification", "true");
        for (String key : new String[]{"trustStore", "trustStoreType", "trustStorePassword"}) {
            String value = System.getProperty("javax.net.ssl." + key);
            if (value != null) settings.setProperty(key, value);
        }
        Path config = Files.createTempFile("iris-tls-", ".properties");
        try (OutputStream out = Files.newOutputStream(config)) {
            settings.store(out, null);
        }
        System.setProperty("com.intersystems.SSLConfigFile", config.toString());
    }

    // IRIS stores ObjectScript expressions in JDBC COLUMN_DEF. Preserve the
    // known SQL equivalents, and never paste arbitrary ObjectScript into SQL.
    static String defaultClause(Column col) {
        if (col.autoIncrement) return " IDENTITY";
        String value = col.defaultValue;
        if (value == null) return "";
        if (value.matches("[-+]?[0-9]+(?:\\.[0-9]+)?")) return " DEFAULT " + value;
        if (value.length() >= 2 && value.startsWith("\"") && value.endsWith("\"")) {
            String text = value.substring(1, value.length() - 1).replace("\"\"", "\"").replace("'", "''");
            return " DEFAULT '" + text + "'";
        }
        return switch (value.toLowerCase(Locale.ROOT)) {
            case "+$h" -> " DEFAULT CURRENT_DATE";
            case "$p($h,\",\",2)" -> " DEFAULT CURRENT_TIME";
            case "##class(%library.posixtime).currenttimestamp(0)" -> " DEFAULT CURRENT_TIMESTAMP";
            case "$username" -> " DEFAULT CURRENT_USER";
            default -> "";
        };
    }

    // VIEW_DEFINITION starts with a column list on its own line on IRIS
    // 2026.3, followed by the SELECT text without the AS keyword.
    static String viewDefinition(Metadata meta) throws SQLException {
        String definition = meta.scalar("SELECT VIEW_DEFINITION FROM INFORMATION_SCHEMA.VIEWS "
            + "WHERE TABLE_SCHEMA=? AND TABLE_NAME=?", 1, meta.schema, meta.req.table);
        if (definition == null || definition.isBlank()) return null;
        String body = definition.strip();
        String columns = "";
        if (body.startsWith("(")) {
            int line = body.indexOf('\n');
            if (line <= 0 || !body.substring(0, line).stripTrailing().endsWith(")"))
                throw new SQLException("无法识别 IRIS 视图的列清单");
            columns = " " + body.substring(0, line).stripTrailing();
            body = body.substring(line + 1).stripLeading();
        }
        return "CREATE VIEW " + meta.db.qualified(meta.req) + columns + " AS\n" + body;
    }
}
