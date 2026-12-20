import java.net.Socket;
import java.security.*;
import java.security.cert.*;
import javax.net.ssl.*;

// HiveAuthUtils clears endpoint identification when the local socket is on a
// loopback interface. A tunnel or port mapping still requires server identity.
// Restore JSSE's standard check in this connection's dedicated worker JVM.
final class HiveTLS extends X509ExtendedTrustManager {
    private final X509ExtendedTrustManager delegate;

    private HiveTLS(X509ExtendedTrustManager delegate) { this.delegate = delegate; }

    static void configure() throws GeneralSecurityException {
        TrustManagerFactory factory = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
        factory.init((KeyStore)null); // Includes this session's optional trusted certificate.
        for (TrustManager candidate : factory.getTrustManagers()) {
            if (candidate instanceof X509ExtendedTrustManager manager) {
                SSLContext context = SSLContext.getInstance("TLS");
                context.init(null,new TrustManager[]{new HiveTLS(manager)},null);
                SSLContext.setDefault(context);
                return;
            }
        }
        throw new KeyManagementException("当前 JDK 缺少支持 Hive TLS 主机名校验的证书管理器");
    }

    @Override public void checkServerTrusted(X509Certificate[] chain, String auth, Socket socket) throws CertificateException {
        if (!(socket instanceof SSLSocket ssl)) throw missingPeer();
        requirePeer(ssl.getHandshakeSession());
        SSLParameters parameters = ssl.getSSLParameters();
        parameters.setEndpointIdentificationAlgorithm("HTTPS");
        ssl.setSSLParameters(parameters);
        delegate.checkServerTrusted(chain,auth,socket);
    }

    @Override public void checkServerTrusted(X509Certificate[] chain, String auth, SSLEngine engine) throws CertificateException {
        if (engine == null) throw missingPeer();
        requirePeer(engine.getHandshakeSession());
        SSLParameters parameters = engine.getSSLParameters();
        parameters.setEndpointIdentificationAlgorithm("HTTPS");
        engine.setSSLParameters(parameters);
        delegate.checkServerTrusted(chain,auth,engine);
    }

    private static void requirePeer(SSLSession session) throws CertificateException {
        if (session == null || session.getPeerHost() == null || session.getPeerHost().isBlank()) throw missingPeer();
    }

    private static CertificateException missingPeer() {
        return new CertificateException("Hive TLS 缺少用于验证的服务器名称");
    }

    @Override public void checkServerTrusted(X509Certificate[] chain, String auth) throws CertificateException {
        throw missingPeer();
    }

    @Override public void checkClientTrusted(X509Certificate[] chain, String auth, Socket socket) throws CertificateException {
        delegate.checkClientTrusted(chain,auth,socket);
    }
    @Override public void checkClientTrusted(X509Certificate[] chain, String auth, SSLEngine engine) throws CertificateException {
        delegate.checkClientTrusted(chain,auth,engine);
    }
    @Override public void checkClientTrusted(X509Certificate[] chain, String auth) throws CertificateException {
        delegate.checkClientTrusted(chain,auth);
    }
    @Override public X509Certificate[] getAcceptedIssuers() { return delegate.getAcceptedIssuers(); }
}
