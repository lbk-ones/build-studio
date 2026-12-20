import java.lang.reflect.*;
import java.sql.*;
import java.util.Properties;
import java.util.logging.Logger;

// Test fixture wrapping a real JDBC driver. Older vendor drivers can supply
// columns and indexes but lack getImportedKeys despite claiming JDBC support.
public final class KeylessDriver implements Driver {
    @Override public Connection connect(String url, Properties props) throws SQLException {
        Connection conn = DriverManager.getConnection(url,props);
        DatabaseMetaData md = conn.getMetaData();
        DatabaseMetaData limited = proxy(DatabaseMetaData.class, (method,args) -> {
            if (method.getName().equals("getImportedKeys")) throw new SQLFeatureNotSupportedException();
            return method.invoke(md,args);
        });
        return proxy(Connection.class,(method,args) ->
            method.getName().equals("getMetaData") ? limited : method.invoke(conn,args));
    }

    interface Delegate { Object invoke(Method method, Object[] args) throws Exception; }

    private static <T> T proxy(Class<T> type, Delegate delegate) {
        return type.cast(Proxy.newProxyInstance(type.getClassLoader(),new Class<?>[]{type},(proxy,method,args) -> {
            try { return delegate.invoke(method,args); }
            catch (InvocationTargetException err) { throw err.getCause(); }
        }));
    }

    @Override public boolean acceptsURL(String url) { return false; }
    @Override public DriverPropertyInfo[] getPropertyInfo(String url, Properties p) { return new DriverPropertyInfo[0]; }
    @Override public int getMajorVersion() { return 1; }
    @Override public int getMinorVersion() { return 0; }
    @Override public boolean jdbcCompliant() { return false; }
    @Override public Logger getParentLogger() { return Logger.getGlobal(); }
}
