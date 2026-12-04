use base64::Engine as _;
use base64::engine::general_purpose::{STANDARD as B64_STD, URL_SAFE_NO_PAD as B64_URL};
use chrono::Utc;
use p256::ecdsa::signature::{Signer as _, Verifier as _};
use p256::ecdsa::{Signature, SigningKey, VerifyingKey};
use p256::pkcs8::{DecodePrivateKey, DecodePublicKey, EncodePrivateKey, EncodePublicKey, LineEnding};
use sha2::{Digest, Sha256};
use std::collections::HashMap;
use std::fs;
use std::path::PathBuf;

use crate::state::data_dir;

pub const SIGNATURE_FORMAT: &str = "torbit-bridge-v1";
pub const HEADER_TIMESTAMP: &str = "X-Torbit-Timestamp";
pub const HEADER_NONCE: &str = "X-Torbit-Nonce";
pub const HEADER_SIGNATURE: &str = "X-Torbit-Signature";
pub const MAX_BODY_BYTES: usize = 2_097_152;

pub fn sha256_hex(data: &[u8]) -> String {
    let mut hasher = Sha256::new();
    hasher.update(data);
    hex::encode(hasher.finalize())
}

pub fn new_nonce() -> String {
    let id = uuid::Uuid::new_v4();
    B64_URL.encode(id.as_bytes())
}

pub fn signed_string(timestamp: &str, nonce: &str, device_id: &str, body: &[u8]) -> String {
    format!(
        "{SIGNATURE_FORMAT}\n{timestamp}\n{nonce}\n{device_id}\n{}",
        sha256_hex(body)
    )
}

#[derive(Clone)]
pub struct P256Signer {
    signing_key: SigningKey,
}

impl P256Signer {
    pub fn from_pkcs8_der(der: &[u8]) -> Result<Self, String> {
        let signing_key =
            SigningKey::from_pkcs8_der(der).map_err(|e| format!("invalid P-256 PKCS#8 key: {e}"))?;
        Ok(Self { signing_key })
    }

    pub fn sign(&self, message: &[u8]) -> [u8; 64] {
        let sig: Signature = self.signing_key.sign(message);
        sig.to_bytes().into()
    }
}

pub fn verify_p1363(spki_base64: &str, message: &[u8], sig_bytes: &[u8]) -> bool {
    let Ok(der) = B64_STD.decode(spki_base64) else {
        return false;
    };
    let Ok(vk) = VerifyingKey::from_public_key_der(&der) else {
        return false;
    };
    let Ok(sig) = Signature::from_slice(sig_bytes) else {
        return false;
    };
    vk.verify(message, &sig).is_ok()
}

pub fn request_headers(
    device_id: &str,
    body: &[u8],
    signer: &P256Signer,
    timestamp: Option<&str>,
    nonce: Option<&str>,
) -> HashMap<String, String> {
    let ts = timestamp
        .filter(|s| !s.is_empty())
        .map(ToOwned::to_owned)
        .unwrap_or_else(|| Utc::now().timestamp().to_string());
    let nc = nonce
        .filter(|s| !s.is_empty())
        .map(ToOwned::to_owned)
        .unwrap_or_else(new_nonce);
    let payload = signed_string(&ts, &nc, device_id, body);
    let sig = signer.sign(payload.as_bytes());
    let mut headers = HashMap::new();
    headers.insert(HEADER_TIMESTAMP.to_string(), ts);
    headers.insert(HEADER_NONCE.to_string(), nc);
    headers.insert(HEADER_SIGNATURE.to_string(), B64_STD.encode(sig));
    headers
}

pub struct CreatedKey {
    pub provider: String,
    pub spki_base64: String,
}

/// File-backed P-256 key store under `<TORBIT_BRIDGE_HOME>/keys/`.
pub struct FileKeyStore {
    dir: PathBuf,
}

impl FileKeyStore {
    pub fn open_default() -> Result<Self, String> {
        let dir = data_dir()?.join("keys");
        fs::create_dir_all(&dir).map_err(|e| format!("create {}: {e}", dir.display()))?;
        Ok(Self { dir })
    }

    fn key_path(&self, name: &str) -> PathBuf {
        self.dir.join(format!("{name}.pkcs8.pem"))
    }

    pub fn create(&self, name: &str) -> Result<CreatedKey, String> {
        let signing_key = SigningKey::random(&mut p256::elliptic_curve::rand_core::OsRng);
        let pem = signing_key
            .to_pkcs8_pem(LineEnding::LF)
            .map_err(|e| format!("encode key: {e}"))?;
        let path = self.key_path(name);
        fs::write(&path, pem.as_bytes()).map_err(|e| format!("write {}: {e}", path.display()))?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let _ = fs::set_permissions(&path, fs::Permissions::from_mode(0o600));
        }
        let spki_der = signing_key
            .verifying_key()
            .to_public_key_der()
            .map_err(|e| format!("encode public key: {e}"))?;
        Ok(CreatedKey {
            provider: "file-p256".to_string(),
            spki_base64: B64_STD.encode(spki_der.as_ref()),
        })
    }

    pub fn open(&self, name: &str) -> Result<P256Signer, String> {
        let path = self.key_path(name);
        let pem = fs::read_to_string(&path).map_err(|e| format!("read {}: {e}", path.display()))?;
        let signing_key =
            SigningKey::from_pkcs8_pem(&pem).map_err(|e| format!("parse {}: {e}", path.display()))?;
        Ok(P256Signer { signing_key })
    }

    pub fn public_key(&self, name: &str) -> Result<String, String> {
        let signer = self.open(name)?;
        let spki_der = signer
            .signing_key
            .verifying_key()
            .to_public_key_der()
            .map_err(|e| format!("encode public key: {e}"))?;
        Ok(B64_STD.encode(spki_der.as_ref()))
    }

    pub fn delete(&self, name: &str) -> Result<(), String> {
        let path = self.key_path(name);
        if path.exists() {
            fs::remove_file(&path).map_err(|e| format!("remove {}: {e}", path.display()))?;
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde::Deserialize;

    #[derive(Deserialize)]
    struct VectorFile {
        device_id: String,
        public_key_spki_base64: String,
        private_key_pkcs8_base64: String,
        vectors: Vec<VectorCase>,
    }

    #[derive(Deserialize)]
    struct VectorCase {
        name: String,
        path: String,
        headers: HashMap<String, String>,
        body_base64: String,
        signed_string_of_original: String,
        expect: VectorExpect,
    }

    #[derive(Deserialize)]
    struct VectorExpect {
        signature_valid: bool,
    }

    #[test]
    fn verifies_all_bridge_signing_vectors() {
        let raw = include_str!("../../../tests/bridge-vectors.json");
        let vf: VectorFile = serde_json::from_str(raw).unwrap();
        for v in &vf.vectors {
            let body = B64_STD.decode(&v.body_base64).unwrap();
            let ts = &v.headers[HEADER_TIMESTAMP];
            let nonce = &v.headers[HEADER_NONCE];
            let sig = B64_STD.decode(&v.headers[HEADER_SIGNATURE]).unwrap_or_default();
            let dev_id = v.path.rsplit('/').next().unwrap_or(&vf.device_id);
            let msg = signed_string(ts, nonce, dev_id, &body);
            if v.expect.signature_valid {
                assert_eq!(msg, v.signed_string_of_original, "vector {}", v.name);
            }
            let valid = verify_p1363(&vf.public_key_spki_base64, msg.as_bytes(), &sig);
            assert_eq!(valid, v.expect.signature_valid, "vector {}", v.name);
        }

        // Also test our P256Signer with the vector private key
        let pkcs8 = B64_STD.decode(&vf.private_key_pkcs8_base64).unwrap();
        let signer = P256Signer::from_pkcs8_der(&pkcs8).unwrap();
        let body = b"hello torbit rust";
        let headers = request_headers(&vf.device_id, body, &signer, Some("1790000000"), Some("test-nonce"));
        let msg = signed_string("1790000000", "test-nonce", &vf.device_id, body);
        let sig = B64_STD.decode(&headers[HEADER_SIGNATURE]).unwrap();
        assert!(verify_p1363(&vf.public_key_spki_base64, msg.as_bytes(), &sig));
    }
}
