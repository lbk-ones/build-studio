import java.io.IOException;
import java.net.*;
import java.sql.*;
import java.util.Properties;
import java.util.logging.Logger;
import javax.net.ssl.*;

// Exercise the actual worker's JSSE defaults without fetching Hive or using a
// database. Like HiveAuthUtils, clear the endpoint check on a loopback socket.
public final class HiveTLSProbe implements Driver {
    @Override public Connection connect(String url, Properties props) throws SQLException {
        URI peer = URI.create(url.substring("jdbc:".length()));
        SSLSocketFactory factory = (SSLSocketFactory)SSLSocketFactory.getDefault();
        try (Socket tcp = new Socket("127.0.0.1",peer.getPort());
             SSLSocket ssl = (SSLSocket)factory.createSocket(tcp,peer.getHost(),peer.getPort(),true)) {
            ssl.setSoTimeout(5000);
            SSLParameters parameters = ssl.getSSLParameters();
            parameters.setEndpointIdentificationAlgorithm(null);
            ssl.setSSLParameters(parameters);
            ssl.startHandshake();
        } catch (SSLHandshakeException failure) {
            throw new SQLException("TLS rejected: "+failure.getMessage());
        } catch (IOException failure) {
            throw new SQLException(failure);
        }
        throw new SQLException("TLS accepted");
    }

    @Override public boolean acceptsURL(String url) { return false; }
    @Override public DriverPropertyInfo[] getPropertyInfo(String url, Properties p) { return new DriverPropertyInfo[0]; }
    @Override public int getMajorVersion() { return 1; }
    @Override public int getMinorVersion() { return 0; }
    @Override public boolean jdbcCompliant() { return false; }
    @Override public Logger getParentLogger() { return Logger.getGlobal(); }
}
