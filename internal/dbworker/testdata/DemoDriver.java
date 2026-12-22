package fixtures;

import java.sql.*;
import java.util.Properties;
import java.util.logging.Logger;

// A separate JDBC JAR for the Studio integration suite. Only accept the exact
// endpoint built from the generic profile, then use strict, in-memory H2 so
// the tests exercise real JDBC without a network server or persistent files.
public final class DemoDriver implements Driver {
    @Override public boolean acceptsURL(String url) {
        return "jdbc:demo://127.0.0.1:5432/books".equals(url);
    }

    @Override public Connection connect(String url, Properties props) throws SQLException {
        if (!acceptsURL(url)) return null;
        if (!"sa".equals(props.getProperty("user")) || props.getProperty("password","").isEmpty())
            throw new SQLException("Missing JDBC credentials");
        return DriverManager.getConnection("jdbc:h2:mem:books;MODE=STRICT",props);
    }

    @Override public DriverPropertyInfo[] getPropertyInfo(String url, Properties props) { return new DriverPropertyInfo[0]; }
    @Override public int getMajorVersion() { return 1; }
    @Override public int getMinorVersion() { return 0; }
    @Override public boolean jdbcCompliant() { return false; }
    @Override public Logger getParentLogger() { return Logger.getGlobal(); }
}
