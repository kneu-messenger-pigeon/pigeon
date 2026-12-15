package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/berejant/go-kneu"
	kneuMocks "github.com/berejant/go-kneu/mocks"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/authorizerapi"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events/mocks"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPingRoute(t *testing.T) {
	router := (&ApiController{}).setupRouter()

	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/healthcheck", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "health", w.Body.String())
}

// the router recovers with pkg/ginrecovery, whose test covers the record
func TestSetupRouterRecovers(t *testing.T) {
	out := &bytes.Buffer{}
	router := (&ApiController{log: logging.NewWithoutTime(out)}).setupRouter()
	router.GET("/panic", func(*gin.Context) {
		panic("boom")
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/panic", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Regexp(t,
		`^\{"level":"ERROR","msg":"request panicked","method":"GET","path":"/panic","error":"boom","stack":"[^"]+"\}\n$`,
		out.String(),
	)
}

func TestGetAuthUrl(t *testing.T) {
	config := Config{
		publicUrl:         "https://pigeon.com",
		listenAddress:     "",
		kafkaHost:         "",
		kneuBaseUri:       "",
		kneuClientId:      0,
		kneuClientSecret:  "",
		jwtSecretKey:      nil,
		appSecret:         "test-secret",
		authStateLifetime: time.Minute * 5,
	}

	t.Run("success", func(t *testing.T) {
		expectedOauthUrl := "https://auth.kneu.edu.ua/oauth?response_type=code&client_id=0&redirect_uri=https%3A%2F%2Fpigeon.com%2Fcomplete&_state_"
		redirectUrl := "https://t.me/test_bot?start"
		client := "telegram"
		clientUserId := "99"

		var receivedState string

		oauthClient := kneuMocks.NewOauthClientInterface(t)
		oauthClient.On(
			"GetOauthUrl", config.publicUrl+"/complete",
			mock.MatchedBy(func(state string) bool {
				receivedState = state
				return true
			}),
		).Return(expectedOauthUrl)

		router := (&ApiController{
			log:         logging.NewWithoutTime(&bytes.Buffer{}),
			oauthClient: oauthClient,
			config:      config,
		}).setupRouter()

		startTime := time.Now().Truncate(jwt.TimePrecision)

		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodPost, "/url", strings.NewReader("client="+client+"&client_user_id="+clientUserId+"&redirect_uri="+url.QueryEscape(redirectUrl)))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth("pigeon", config.appSecret)
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)

		response := authorizerapi.GetAuthUrlResponse{}
		err := json.NewDecoder(w.Body).Decode(&response)
		assert.NoError(t, err)

		assert.Equal(t, expectedOauthUrl, response.AuthUrl)

		authOptionsClaims := authorizerapi.AuthOptionsClaims{}
		_, err = jwtParser.ParseWithClaims(
			receivedState, &authOptionsClaims,
			func(token *jwt.Token) (interface{}, error) {
				return config.jwtSecretKey, nil
			},
		)

		assert.Equal(t, redirectUrl, authOptionsClaims.RedirectUri)
		assert.Equal(t, client, authOptionsClaims.Client)
		assert.Equal(t, clientUserId, authOptionsClaims.ClientUserId)

		assert.GreaterOrEqual(t, response.ExpireAt, startTime.Add(config.authStateLifetime))
		assert.LessOrEqual(t, response.ExpireAt, time.Now().Add(config.authStateLifetime))
		assert.Equal(t, authOptionsClaims.ExpiresAt.Time, response.ExpireAt)
	})

	t.Run("error", func(t *testing.T) {

		router := (&ApiController{
			log:    logging.NewWithoutTime(&bytes.Buffer{}),
			config: config,
		}).setupRouter()

		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodPost, "/url", strings.NewReader(""))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth("pigeon", config.appSecret)
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Equal(t, "{\"error\":\"Wrong request data\"}", w.Body.String())
	})

	t.Run("state build failed", func(t *testing.T) {
		// the state is signed with a method that the HMAC key of the config does not fit
		stateSigningMethod = jwt.SigningMethodRS512
		t.Cleanup(func() { stateSigningMethod = jwt.SigningMethodHS512 })

		out := &bytes.Buffer{}
		router := (&ApiController{
			log:    logging.NewWithoutTime(out),
			config: config,
		}).setupRouter()

		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodPost, "/url", strings.NewReader("client=telegram&client_user_id=99&redirect_uri="+url.QueryEscape(testBotDeepLink)))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth("pigeon", config.appSecret)
		router.ServeHTTP(w, req)

		// a failure of the authorizer, not a wrong request
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Equal(t, `{"error":"State build failed"}`, w.Body.String())
		assert.Equal(t,
			`{"level":"ERROR","msg":"state build failed","error":"key is of invalid type: RSA sign expects *rsa.PrivateKey"}`+"\n",
			out.String(),
		)
	})

	// the login is confirmed in the bot, through the code added to its deep link: no other redirect can do it
	for _, redirectUri := range []string{"", "https://example.com/redirect", "http://t.me/test_bot?start", "https://t.me/test_bot", "https://t.me.example.com/x?start", "%zz"} {
		t.Run("error redirect_uri "+redirectUri, func(t *testing.T) {
			router := (&ApiController{
				log:    logging.NewWithoutTime(&bytes.Buffer{}),
				config: config,
			}).setupRouter()

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodPost, "/url", strings.NewReader("client=telegram&client_user_id=99&redirect_uri="+url.QueryEscape(redirectUri)))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.SetBasicAuth("pigeon", config.appSecret)
			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Equal(t, "{\"error\":\"Wrong request data\"}", w.Body.String())
		})
	}
}

func TestCompleteAuth(t *testing.T) {
	config := Config{
		publicUrl:         "https://pigeon.com",
		listenAddress:     "",
		kafkaHost:         "",
		kneuBaseUri:       "",
		kneuClientId:      0,
		kneuClientSecret:  "",
		jwtSecretKey:      nil,
		appSecret:         "test-secret",
		authStateLifetime: time.Minute * 5,
	}

	t.Run("success", func(t *testing.T) {
		t.Run("success custom redirect", func(t *testing.T) {
			client := "telegram"
			clientUserId := "999"
			code := "qwerty1234"
			userId := uint(999)
			studentId := uint(123)

			oauthClient := kneuMocks.NewOauthClientInterface(t)
			apiClient := kneuMocks.NewApiClientInterface(t)

			writer := mocks.NewWriterInterface(t)

			tokenResponse := kneu.OauthTokenResponse{
				AccessToken: "test-access-token",
				TokenType:   "Bearer",
				ExpiresIn:   7200,
				UserId:      userId,
			}

			// both requests to KNEU get the context of the request of the browser
			requestCtx, cancelRequest := context.WithCancel(context.Background())
			defer cancelRequest()

			oauthClient.On("GetOauthToken", requestCtx, config.publicUrl+"/complete", code).Return(tokenResponse, nil).Once()

			userMeResponse := kneu.UserMeResponse{
				Id:           userId,
				Email:        "example@kneu.edu.ua",
				Name:         "Коваль Валера Павлович",
				LastName:     "Коваль",
				FirstName:    "Валера",
				MiddleName:   "Павлович",
				Type:         "student",
				StudentId:    studentId,
				GroupId:      12,
				Gender:       "male",
				TeacherId:    0,
				DepartmentId: 0,
			}
			apiClient.On("GetUserMe", requestCtx).Return(userMeResponse, nil).Once()

			payload, _ := json.Marshal(events.UserAuthorizedEvent{
				Client:       client,
				ClientUserId: clientUserId,
				StudentId:    studentId,
				LastName:     "Коваль",
				FirstName:    "Валера",
				MiddleName:   "Павлович",
				Gender:       events.Male,
			})

			expectedMessage := kafka.Message{
				Key:   []byte(events.UserAuthorizedEventName),
				Value: payload,
			}
			var codeHash string
			writer.On("WriteMessages", context.Background(), matchLoginMessage(expectedMessage, &codeHash)).Return(nil).Once()

			out := &bytes.Buffer{}
			controller := &ApiController{
				log:         logging.NewWithoutTime(out),
				writer:      writer,
				config:      config,
				oauthClient: oauthClient,
				apiClientFactory: func(token string) kneu.ApiClientInterface {
					assert.Equal(t, tokenResponse.AccessToken, token)
					return apiClient
				},
				countCache: NewCountCache(1),
			}

			router := (controller).setupRouter()

			authOptionsClaims := authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "pigeonAuthorizer",
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
				},
				Client:       client,
				ClientUserId: clientUserId,
				RedirectUri:  testBotDeepLink,
				KneuUserId:   0,
			}

			state, _ := controller.buildState(authOptionsClaims)

			w := httptest.NewRecorder()
			req, _ := http.NewRequestWithContext(requestCtx, http.MethodGet, "/complete?code="+code+"&state="+state, nil)

			router.ServeHTTP(w, req)

			confirmationCode := assertConfirmPage(t, w, codeHash)

			// a reload: the same page, without KNEU, whose code is spent, and without a second login
			shownAgainBefore := confirmPageShownAgainTotal.Get()
			w = httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, confirmationCode, assertConfirmPage(t, w, codeHash))
			assert.Equal(t, shownAgainBefore+1, confirmPageShownAgainTotal.Get())
			assert.Empty(t, out.String(), "a login that succeeds writes no record")
		})

		t.Run("reload_after_code_expired", func(t *testing.T) {
			code := "qwerty1234"

			controller := &ApiController{
				log:         logging.NewWithoutTime(&bytes.Buffer{}),
				writer:      mocks.NewWriterInterface(t),
				config:      config,
				oauthClient: kneuMocks.NewOauthClientInterface(t),
				countCache:  NewCountCache(1),
			}
			router := controller.setupRouter()

			state, _ := controller.buildState(authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
				},
				Client:       "telegram",
				ClientUserId: "999",
				RedirectUri:  testBotDeepLink,
			})
			shownAt := time.Now().Add(-events.ConfirmationCodeLifetime)
			controller.shownLogins.Set(state, code, events.NewConfirmationCode(), shownAt)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code="+code+"&state="+state, nil)
			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "Час на підтвердження входу минув")
			assert.NotContains(t, w.Body.String(), "t.me")
		})

		t.Run("success_admin", func(t *testing.T) {
			client := "telegram"
			clientUserId := "999"
			code := "qwerty1234"

			oauthClient := kneuMocks.NewOauthClientInterface(t)

			tokenResponse := kneu.OauthTokenResponse{
				AccessToken: "test-access-tokem",
				TokenType:   "Bearer",
				ExpiresIn:   7200,
				UserId:      adminUserid,
			}

			oauthClient.On("GetOauthToken", mock.Anything, config.publicUrl+"/complete", code).Return(tokenResponse, nil)

			controller := &ApiController{
				log:         logging.NewWithoutTime(&bytes.Buffer{}),
				config:      config,
				oauthClient: oauthClient,
				countCache:  NewCountCache(1),
			}

			router := (controller).setupRouter()

			authOptionsClaims := authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "pigeonAuthorizer",
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
				},
				Client:       client,
				ClientUserId: clientUserId,
				RedirectUri:  testBotDeepLink,
				KneuUserId:   0,
			}

			state, _ := controller.buildState(authOptionsClaims)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code="+code+"&state="+state, nil)

			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusOK, w.Code)

			body := w.Body.String()

			assert.Contains(t, body, "state")
			assert.Contains(t, body, `action="`+config.publicUrl+`/admin"`)
			assert.Contains(t, body, `name="student_id"`)
		})
	})

	t.Run("error", func(t *testing.T) {
		t.Run("error_not_student", func(t *testing.T) {
			client := "telegram"
			clientUserId := "999"
			finalRedirectUri := testBotDeepLink
			code := "qwerty1234"
			userId := uint(999)

			oauthClient := kneuMocks.NewOauthClientInterface(t)
			apiClient := kneuMocks.NewApiClientInterface(t)

			tokenResponse := kneu.OauthTokenResponse{
				AccessToken: "test-access-tokem",
				TokenType:   "Bearer",
				ExpiresIn:   7200,
				UserId:      userId,
			}

			oauthClient.On("GetOauthToken", mock.Anything, config.publicUrl+"/complete", code).Return(tokenResponse, nil)

			userMeResponse := kneu.UserMeResponse{
				Id:           userId,
				Email:        "example@kneu.edu.ua",
				Name:         "Коваль Валера Павлович",
				LastName:     "Коваль",
				FirstName:    "Валера",
				MiddleName:   "Павлович",
				Type:         "teacher",
				StudentId:    0,
				GroupId:      12,
				Gender:       "male",
				TeacherId:    655,
				DepartmentId: 0,
			}
			apiClient.On("GetUserMe", mock.Anything).Return(userMeResponse, nil)

			oauthClient.On("GetOauthToken", mock.Anything, config.publicUrl+"/complete", code).Return(tokenResponse, nil)

			controller := &ApiController{
				log:         logging.NewWithoutTime(&bytes.Buffer{}),
				config:      config,
				oauthClient: oauthClient,
				apiClientFactory: func(token string) kneu.ApiClientInterface {
					assert.Equal(t, tokenResponse.AccessToken, token)
					return apiClient
				},
				countCache: NewCountCache(1),
			}

			router := (controller).setupRouter()

			authOptionsClaims := authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "pigeonAuthorizer",
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
				},
				Client:       client,
				ClientUserId: clientUserId,
				RedirectUri:  finalRedirectUri,
				KneuUserId:   0,
			}

			state, _ := controller.buildState(authOptionsClaims)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code="+code+"&state="+state, nil)

			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "Не вдалося завершити авторизацію")
			assert.Contains(t, w.Body.String(), "Вам потрібно використати особистий кабінет студента")
		})

		t.Run("error_expired_state", func(t *testing.T) {
			client := "telegram"
			clientUserId := "999"
			finalRedirectUri := testBotDeepLink
			code := "qwerty1234"

			oauthClient := kneuMocks.NewOauthClientInterface(t)
			apiClient := kneuMocks.NewApiClientInterface(t)

			tokenResponse := kneu.OauthTokenResponse{}

			out := &bytes.Buffer{}
			controller := &ApiController{
				log:         logging.NewWithoutTime(out),
				config:      config,
				oauthClient: oauthClient,
				apiClientFactory: func(token string) kneu.ApiClientInterface {
					assert.Equal(t, tokenResponse.AccessToken, token)
					return apiClient
				},
				countCache: NewCountCache(1),
			}

			router := (controller).setupRouter()

			authOptionsClaims := authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "pigeonAuthorizer",
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour * 6)),
				},
				Client:       client,
				ClientUserId: clientUserId,
				RedirectUri:  finalRedirectUri,
				KneuUserId:   0,
			}

			state, _ := controller.buildState(authOptionsClaims)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code="+code+"&state="+state, nil)

			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "Не вдалося завершити авторизацію")
			assert.Contains(t, w.Body.String(), "Посилання для авторизації через сайт КНЕУ отримане через бот недійсне. Отримайте нове посилання надіславши боту команду /start")
			assert.Empty(t, out.String(), "an expired link is counted, not logged")
		})

		t.Run("error_wrong_state", func(t *testing.T) {
			code := "qwerty1234"

			oauthClient := kneuMocks.NewOauthClientInterface(t)
			apiClient := kneuMocks.NewApiClientInterface(t)

			tokenResponse := kneu.OauthTokenResponse{}

			out := &bytes.Buffer{}
			controller := &ApiController{
				log:         logging.NewWithoutTime(out),
				config:      config,
				oauthClient: oauthClient,
				apiClientFactory: func(token string) kneu.ApiClientInterface {
					assert.Equal(t, tokenResponse.AccessToken, token)
					return apiClient
				},
				countCache: NewCountCache(1),
			}

			router := (controller).setupRouter()

			state := "ahahahahahahahah"

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code="+code+"&state="+state, nil)

			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "Не вдалося завершити авторизацію")
			assert.Contains(t, w.Body.String(), "Некорректне посилання для авторизації через сайт КНЕУ")
			assert.Equal(t, `{"level":"WARN","msg":"state parse failed","error":"token is malformed: token contains an invalid number of segments"}`+"\n", out.String())
		})

		// a login that cannot be confirmed in the bot stops before the token is asked for
		t.Run("error_no_confirm_redirect", func(t *testing.T) {
			out := &bytes.Buffer{}
			controller := &ApiController{
				log:         logging.NewWithoutTime(out),
				config:      config,
				oauthClient: kneuMocks.NewOauthClientInterface(t),
				countCache:  NewCountCache(1),
			}

			router := (controller).setupRouter()

			state, _ := controller.buildState(authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "pigeonAuthorizer",
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
				},
				Client:       "telegram",
				ClientUserId: "999",
				RedirectUri:  "",
			})

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code=qwerty1234&state="+state, nil)

			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "Некорректне посилання для авторизації через сайт КНЕУ")
			assert.Equal(t, `{"level":"WARN","msg":"state parse failed","error":"`+errNoConfirmRedirectUri.Error()+`"}`+"\n", out.String())
		})

		t.Run("error_fail_to_get_token", func(t *testing.T) {
			client := "telegram"
			clientUserId := "999"
			finalRedirectUri := testBotDeepLink
			code := "qwerty1234"

			oauthClient := kneuMocks.NewOauthClientInterface(t)
			apiClient := kneuMocks.NewApiClientInterface(t)

			tokenResponse := kneu.OauthTokenResponse{}

			expectedError := errors.New("dummy expectedError")

			oauthClient.On("GetOauthToken", mock.Anything, config.publicUrl+"/complete", code).Return(tokenResponse, expectedError)

			out := &bytes.Buffer{}
			controller := &ApiController{
				log:         logging.NewWithoutTime(out),
				config:      config,
				oauthClient: oauthClient,
				apiClientFactory: func(token string) kneu.ApiClientInterface {
					assert.Equal(t, tokenResponse.AccessToken, token)
					return apiClient
				},
				countCache: NewCountCache(1),
			}

			router := (controller).setupRouter()

			authOptionsClaims := authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "pigeonAuthorizer",
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
				},
				Client:       client,
				ClientUserId: clientUserId,
				RedirectUri:  finalRedirectUri,
				KneuUserId:   0,
			}

			state, _ := controller.buildState(authOptionsClaims)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code="+code+"&state="+state, nil)

			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "Не вдалося завершити авторизацію")
			assert.Contains(t, w.Body.String(), "Помилка отримання токена")
			assert.Equal(t, `{"level":"ERROR","msg":"kneu token request failed","error":"dummy expectedError"}`+"\n", out.String())
		})

		t.Run("error_fail_to_get_user_me", func(t *testing.T) {
			client := "telegram"
			clientUserId := "999"
			finalRedirectUri := testBotDeepLink
			code := "qwerty1234"
			userId := uint(999)

			oauthClient := kneuMocks.NewOauthClientInterface(t)
			apiClient := kneuMocks.NewApiClientInterface(t)

			tokenResponse := kneu.OauthTokenResponse{
				AccessToken: "test-access-token",
				TokenType:   "Bearer",
				ExpiresIn:   7200,
				UserId:      userId,
			}

			oauthClient.On("GetOauthToken", mock.Anything, config.publicUrl+"/complete", code).Return(tokenResponse, nil)

			expectedError := errors.New("dummy expectedError")
			userMeResponse := kneu.UserMeResponse{}
			apiClient.On("GetUserMe", mock.Anything).Return(userMeResponse, expectedError)

			out := &bytes.Buffer{}
			controller := &ApiController{
				log:         logging.NewWithoutTime(out),
				config:      config,
				oauthClient: oauthClient,
				apiClientFactory: func(token string) kneu.ApiClientInterface {
					assert.Equal(t, tokenResponse.AccessToken, token)
					return apiClient
				},
				countCache: NewCountCache(1),
			}

			router := (controller).setupRouter()

			authOptionsClaims := authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "pigeonAuthorizer",
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
				},
				Client:       client,
				ClientUserId: clientUserId,
				RedirectUri:  finalRedirectUri,
				KneuUserId:   0,
			}

			state, _ := controller.buildState(authOptionsClaims)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code="+code+"&state="+state, nil)

			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "Не вдалося завершити авторизацію")
			assert.Contains(t, w.Body.String(), "Помилка отримання даних користувача")
			assert.Equal(t, `{"level":"ERROR","msg":"kneu user request failed","error":"dummy expectedError"}`+"\n", out.String())
		})

		t.Run("error_fail_finish_auth", func(t *testing.T) {
			client := "telegram"
			clientUserId := "999"
			finalRedirectUri := testBotDeepLink
			code := "qwerty1234"
			studentId := uint(123)
			userId := uint(999)

			oauthClient := kneuMocks.NewOauthClientInterface(t)
			apiClient := kneuMocks.NewApiClientInterface(t)
			writer := mocks.NewWriterInterface(t)

			tokenResponse := kneu.OauthTokenResponse{
				AccessToken: "test-access-token",
				TokenType:   "Bearer",
				ExpiresIn:   7200,
				UserId:      userId,
			}

			oauthClient.On("GetOauthToken", mock.Anything, config.publicUrl+"/complete", code).Return(tokenResponse, nil)

			userMeResponse := kneu.UserMeResponse{
				Id:           userId,
				Email:        "example@kneu.edu.ua",
				Name:         "Коваль Валера Павлович",
				LastName:     "Коваль",
				FirstName:    "Валера",
				MiddleName:   "Павлович",
				Type:         "student",
				StudentId:    studentId,
				GroupId:      12,
				Gender:       "male",
				TeacherId:    0,
				DepartmentId: 0,
			}
			apiClient.On("GetUserMe", mock.Anything).Return(userMeResponse, nil)

			payload, _ := json.Marshal(events.UserAuthorizedEvent{
				Client:       client,
				ClientUserId: clientUserId,
				StudentId:    studentId,
				LastName:     "Коваль",
				FirstName:    "Валера",
				MiddleName:   "Павлович",
				Gender:       events.Male,
			})

			expectedMessage := kafka.Message{
				Key:   []byte(events.UserAuthorizedEventName),
				Value: payload,
			}

			writerError := errors.New("dummy error")
			var codeHash string
			writer.On("WriteMessages", context.Background(), matchLoginMessage(expectedMessage, &codeHash)).Return(writerError)

			out := &bytes.Buffer{}

			controller := &ApiController{
				log:         logging.NewWithoutTime(out),
				config:      config,
				oauthClient: oauthClient,
				writer:      writer,
				apiClientFactory: func(token string) kneu.ApiClientInterface {
					assert.Equal(t, tokenResponse.AccessToken, token)
					return apiClient
				},
				countCache: NewCountCache(1),
			}

			router := (controller).setupRouter()

			authOptionsClaims := authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "pigeonAuthorizer",
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
				},
				Client:       client,
				ClientUserId: clientUserId,
				RedirectUri:  finalRedirectUri,
				KneuUserId:   0,
			}

			state, _ := controller.buildState(authOptionsClaims)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code="+code+"&state="+state, nil)

			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "Не вдалося завершити авторизацію")
			assert.Contains(t, w.Body.String(), "Помилка завершення авторизації")
			assert.Equal(t, `{"level":"ERROR","msg":"login event write failed","error":"dummy error"}`+"\n", out.String())
		})

		t.Run("error_admin", func(t *testing.T) {
			client := "telegram"
			clientUserId := "999"
			code := "qwerty1234"

			oauthClient := kneuMocks.NewOauthClientInterface(t)

			tokenResponse := kneu.OauthTokenResponse{
				AccessToken: "test-access-tokem",
				TokenType:   "Bearer",
				ExpiresIn:   7200,
				UserId:      adminUserid,
			}

			oauthClient.On("GetOauthToken", mock.Anything, config.publicUrl+"/complete", code).Return(tokenResponse, nil)

			controller := &ApiController{
				log:         logging.NewWithoutTime(&bytes.Buffer{}),
				config:      config,
				oauthClient: oauthClient,
				countCache:  NewCountCache(1),
			}

			router := (controller).setupRouter()

			authOptionsClaims := authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "pigeonAuthorizer",
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
				},
				Client:       client,
				ClientUserId: clientUserId,
				RedirectUri:  testBotDeepLink,
				KneuUserId:   0,
			}

			state, _ := controller.buildState(authOptionsClaims)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code="+code+"&state="+state, nil)

			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusOK, w.Code)

			body := w.Body.String()

			assert.Contains(t, body, "state")
			assert.Contains(t, body, `action="`+config.publicUrl+`/admin"`)
			assert.Contains(t, body, `name="student_id"`)
		})

		t.Run("error_admin_state_build", func(t *testing.T) {
			code := "qwerty1234"

			oauthClient := kneuMocks.NewOauthClientInterface(t)
			oauthClient.On("GetOauthToken", mock.Anything, config.publicUrl+"/complete", code).Return(kneu.OauthTokenResponse{
				AccessToken: "test-access-tokem",
				UserId:      adminUserid,
			}, nil)

			out := &bytes.Buffer{}
			controller := &ApiController{
				log:         logging.NewWithoutTime(out),
				config:      config,
				oauthClient: oauthClient,
				countCache:  NewCountCache(1),
			}

			router := (controller).setupRouter()

			state, _ := controller.buildState(authorizerapi.AuthOptionsClaims{
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "pigeonAuthorizer",
					ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
				},
				Client:       "telegram",
				ClientUserId: "999",
				RedirectUri:  testBotDeepLink,
			})

			// the state of the admin form is signed with a method that the HMAC key of the config does not fit
			stateSigningMethod = jwt.SigningMethodRS512
			t.Cleanup(func() { stateSigningMethod = jwt.SigningMethodHS512 })

			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/complete?code="+code+"&state="+state, nil)

			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "Не вдалося завершити авторизацію")
			assert.Contains(t, w.Body.String(), "Помилка завершення авторизації")
			assert.NotContains(t, w.Body.String(), `name="student_id"`)
			assert.Equal(t,
				`{"level":"ERROR","msg":"admin state build failed","error":"key is of invalid type: RSA sign expects *rsa.PrivateKey"}`+"\n",
				out.String(),
			)
		})
	})

}

func TestCompleteAdminAuth(t *testing.T) {
	config := Config{
		publicUrl:         "https://pigeon.com",
		listenAddress:     "",
		kafkaHost:         "",
		kneuBaseUri:       "",
		kneuClientId:      0,
		kneuClientSecret:  "",
		jwtSecretKey:      nil,
		appSecret:         "test-secret",
		authStateLifetime: time.Minute * 5,
	}

	t.Run("success", func(t *testing.T) {
		client := "telegram"
		clientUserId := "999"
		studentId := uint(123)

		writer := mocks.NewWriterInterface(t)

		payload, _ := json.Marshal(events.UserAuthorizedEvent{
			Client:       client,
			ClientUserId: clientUserId,
			StudentId:    studentId,
			LastName:     "Адмін",
			FirstName:    "Адмін#123",
			MiddleName:   "Адмін",
			Gender:       events.UnknownGender,
		})

		expectedMessage := kafka.Message{
			Key:   []byte(events.UserAuthorizedEventName),
			Value: payload,
		}
		var codeHash string
		writer.On("WriteMessages", context.Background(), matchLoginMessage(expectedMessage, &codeHash)).Return(nil)

		controller := &ApiController{
			log:    logging.NewWithoutTime(&bytes.Buffer{}),
			writer: writer,
			config: config,
		}

		router := (controller).setupRouter()

		authOptionsClaims := authorizerapi.AuthOptionsClaims{
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    "pigeonAuthorizer",
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
			},
			Client:       client,
			ClientUserId: clientUserId,
			RedirectUri:  testBotDeepLink,
			KneuUserId:   adminUserid,
		}

		state, _ := controller.buildState(authOptionsClaims)

		w := httptest.NewRecorder()

		postData := "state=" + state + "&student_id=" + strconv.FormatUint(uint64(studentId), 10)
		req, _ := http.NewRequest(http.MethodPost, "/admin", strings.NewReader(postData))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		router.ServeHTTP(w, req)
		assertConfirmPage(t, w, codeHash)
		// the CSP of the admin form gives way to the one of the page
		assert.Contains(t, w.Header().Get("Content-Security-Policy"), "style-src 'nonce-")
	})

	t.Run("empty_student_id", func(t *testing.T) {
		client := "telegram"
		clientUserId := "999"

		controller := &ApiController{
			log:    logging.NewWithoutTime(&bytes.Buffer{}),
			config: config,
		}

		router := (controller).setupRouter()

		authOptionsClaims := authorizerapi.AuthOptionsClaims{
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    "pigeonAuthorizer",
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(config.authStateLifetime)),
			},
			Client:       client,
			ClientUserId: clientUserId,
			RedirectUri:  testBotDeepLink,
			KneuUserId:   adminUserid,
		}

		state, _ := controller.buildState(authOptionsClaims)

		w := httptest.NewRecorder()

		req, _ := http.NewRequest(http.MethodPost, "/admin", strings.NewReader("state="+state+"&student_id=0"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		router.ServeHTTP(w, req)

		body := w.Body.String()

		assert.Contains(t, body, "state")
		assert.Contains(t, body, `action="`+config.publicUrl+`/admin"`)
		assert.Contains(t, body, `name="student_id"`)
	})

	t.Run("error_state", func(t *testing.T) {
		controller := &ApiController{
			log:    logging.NewWithoutTime(&bytes.Buffer{}),
			config: config,
		}

		router := (controller).setupRouter()

		w := httptest.NewRecorder()

		req, _ := http.NewRequest(http.MethodPost, "/admin", strings.NewReader("state=wrong-test&student_id=12"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "Не вдалося завершити авторизацію")
	})
}

const testBotDeepLink = "https://t.me/test_bot?start"

// matchLoginMessage matches the login event written to Kafka as expected, apart from its confirmation code
// hash, which is random: it keeps that in codeHash.
func matchLoginMessage(expected kafka.Message, codeHash *string) any {
	return mock.MatchedBy(func(actual kafka.Message) bool {
		var expectedEvent, actualEvent events.UserAuthorizedEvent
		if string(actual.Key) != string(expected.Key) ||
			json.Unmarshal(expected.Value, &expectedEvent) != nil || json.Unmarshal(actual.Value, &actualEvent) != nil {
			return false
		}

		*codeHash = actualEvent.ConfirmationCodeHash
		actualEvent.ConfirmationCodeHash = ""
		return actualEvent == expectedEvent
	})
}

// confirmButtonPattern finds the deep link of the button on the page that asks to confirm the login.
var confirmButtonPattern = regexp.MustCompile(`<a class="button" href="https://t\.me/test_bot\?start=([^"]*)"`)

// assertConfirmPage checks that the login shows the page that asks to confirm it in the bot, with the
// confirmation code whose hash the login event carries, and returns the code.
func assertConfirmPage(t *testing.T, w *httptest.ResponseRecorder, codeHash string) (code string) {
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
	csp := w.Header().Get("Content-Security-Policy")
	assert.Contains(t, csp, "default-src 'none'")
	assert.NotContains(t, csp, "script-src")

	body := w.Body.String()
	assert.Contains(t, body, "Підтвердити в Telegram")
	assert.NotContains(t, body, "<script")
	nonce := regexp.MustCompile(`<style nonce="([^"]+)">`).FindStringSubmatch(body)
	if assert.NotNil(t, nonce, body) {
		assert.Contains(t, csp, "style-src 'nonce-"+nonce[1]+"'")
	}
	assert.Contains(t, body, `<svg class="qr"`)

	match := confirmButtonPattern.FindStringSubmatch(body)
	if !assert.NotNil(t, match, body) {
		return ""
	}
	code = match[1]
	assert.True(t, events.IsConfirmationCode(code), code)
	assert.Equal(t, events.ConfirmationCodeHash(code), codeHash)
	return code
}
